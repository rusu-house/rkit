package dispatch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"rkit/internal/args"
	"rkit/internal/core"
	"rkit/internal/run"
	"strings"
	"time"
)

type workload struct {
	ID        string   `json:"id"`
	Seconds   int      `json:"seconds"`
	After     []string `json:"after"`
	Resources []string `json:"resources"`
}

type planRequest struct {
	Startup *int       `json:"startup_seconds"`
	Merge   *int       `json:"merge_seconds"`
	Limit   int        `json:"limit"`
	Tasks   []workload `json:"tasks"`
}

func workerPlan(argv []string) int {
	parsed, err := args.Parse(argv, "", "")
	if err != nil {
		return fail(2, err)
	}
	if len(parsed.Pos) != 1 {
		return fail(2, "Specify one plan file or - for stdin")
	}
	src := os.Stdin
	if parsed.Pos[0] != "-" {
		f, err := os.Open(parsed.Pos[0])
		if err != nil {
			return fail(2, err)
		}
		defer f.Close()
		src = f
	}
	const maxPlanBytes = 64 << 10
	data, err := io.ReadAll(io.LimitReader(src, maxPlanBytes+1))
	if err != nil || len(data) > maxPlanBytes {
		return fail(2, "Expected at most 64 KiB")
	}
	out, err := estimatePlan(data, run.MeasureOverhead(core.StateRoot(), time.Now().Add(-run.OverheadWindow)))
	if err != nil {
		return fail(2, err)
	}
	return emit(out, true)
}

type planEstimate struct {
	Direct         *int             `json:"direct_seconds"`
	Elapsed        *int             `json:"estimated_seconds"`
	ExtraAgents    int              `json:"extra_agents"`
	MeasuredRuns   *overheadSamples `json:"measured_runs,omitempty"`
	Merge          *int             `json:"merge_seconds"`
	OverheadKnown  bool             `json:"overhead_known"`
	OverheadSource overheadSource   `json:"overhead_source"`
	Saved          *int             `json:"saved_seconds"`
	Startup        *int             `json:"startup_seconds"`
	Waves          []workWave       `json:"waves"`
}

type overheadSamples struct {
	Days    int `json:"days"`
	Merge   int `json:"merge"`
	Startup int `json:"startup"`
}

type overheadSource struct {
	Merge   string `json:"merge_seconds"`
	Startup string `json:"startup_seconds"`
}

func chooseOverhead(given, measured *int) (*int, string) {
	switch {
	case given != nil:
		return given, "given"
	case measured != nil:
		return measured, "measured"
	default:
		return nil, "unknown"
	}
}

func estimatePlan(data []byte, measured run.Overhead) (*planEstimate, error) {
	p, err := decodePlan(data)
	if err != nil {
		return nil, err
	}
	var source overheadSource
	p.Startup, source.Startup = chooseOverhead(p.Startup, measured.Startup)
	p.Merge, source.Merge = chooseOverhead(p.Merge, measured.Merge)
	result, err := p.schedule()
	if err != nil {
		return nil, err
	}
	out := &planEstimate{
		Waves: result.waves, ExtraAgents: result.extra,
		Startup: p.Startup, Merge: p.Merge, OverheadSource: source, OverheadKnown: p.Startup != nil && p.Merge != nil,
	}
	if source.Startup != "given" || source.Merge != "given" {
		out.MeasuredRuns = &overheadSamples{
			Days:    int(run.OverheadWindow / (24 * time.Hour)),
			Startup: measured.StartupSamples, Merge: measured.MergeSamples,
		}
	}
	direct := 0
	for _, t := range p.Tasks {
		if t.Seconds == 0 {
			return out, nil
		}
		direct += t.Seconds
	}
	saved := direct - result.seconds
	out.Direct, out.Elapsed, out.Saved = &direct, &result.seconds, &saved
	return out, nil
}

func decodePlan(data []byte) (planRequest, error) {
	var p planRequest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil || decoder.Decode(new(any)) != io.EOF {
		return p, errors.New("Expected a single JSON scheduling request")
	}
	if p.Limit == 0 {
		p.Limit = 3
	}
	if len(p.Tasks) == 0 || len(p.Tasks) > 128 || p.Limit < 1 || p.Limit > 8 {
		return p, errors.New("Specify 1..128 tasks and a limit of 1..8")
	}
	for _, cost := range []*int{p.Startup, p.Merge} {
		if cost != nil && (*cost < 0 || *cost > 86400) {
			return p, errors.New("Overhead must be between 0 and 86400 seconds")
		}
	}
	ids := map[string]bool{}
	for _, t := range p.Tasks {
		if strings.TrimSpace(t.ID) == "" || ids[t.ID] || t.Seconds < 0 || t.Seconds > 86400 {
			return p, errors.New("Each task needs a unique ID and 0..86400 seconds")
		}
		ids[t.ID] = true
		for i, k := range t.Resources {
			if strings.TrimSpace(k) == "" || strings.HasPrefix(k, "/") || strings.Contains(k, "\\") || path.Clean(k) != k || k == ".." || strings.HasPrefix(k, "../") {
				return p, fmt.Errorf("Use a canonical relative resource for %s", t.ID)
			}
			t.Resources[i] = strings.ToLower(k)
		}
	}
	for _, t := range p.Tasks {
		for _, id := range t.After {
			if !ids[id] {
				return p, fmt.Errorf("Unknown dependency %s", id)
			}
		}
	}
	return p, nil
}
