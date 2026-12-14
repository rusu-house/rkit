package dispatch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"rkit/internal/core"
	"rkit/internal/run"
	"slices"
	"strings"
	"time"
)

type workload struct {
	ID        string   `json:"id"`
	Seconds   int      `json:"seconds"`
	After     []string `json:"after"`
	Resources []string `json:"resources"`
}
type batchEstimate struct {
	Startup *int       `json:"startup_seconds"`
	Merge   *int       `json:"merge_seconds"`
	Limit   int        `json:"limit"`
	Tasks   []workload `json:"tasks"`
}

func workerPlan(args []string) int {
	if len(args) != 1 {
		return fail(2, "Specify one plan file or - for stdin")
	}
	src := os.Stdin
	if args[0] != "-" {
		f, e := os.Open(args[0])
		if e != nil {
			return fail(2, e)
		}
		defer f.Close()
		src = f
	}
	data, e := io.ReadAll(io.LimitReader(src, 65537))
	if e != nil || len(data) > 65536 {
		return fail(2, "Expected at most 64 KiB")
	}
	out, e := estimatePlan(data, run.MeasureOverhead(core.StateRoot(), time.Now().Add(-run.OverheadWindow)))
	if e != nil {
		return fail(2, e)
	}
	return emit(out, true)
}

func exclusive(a, b workload) bool {
	if a.Resources == nil || b.Resources == nil || a.Seconds == 0 || b.Seconds == 0 {
		return true
	}
	for _, x := range a.Resources {
		for _, y := range b.Resources {
			if x == "." || y == "." || x == y || strings.HasPrefix(x, y+"/") || strings.HasPrefix(y, x+"/") {
				return true
			}
		}
	}
	return false
}

func estimatePlan(data []byte, measured run.Overhead) (object, error) {
	var p batchEstimate
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("Expected a single JSON scheduling request")
	}
	if p.Limit == 0 {
		p.Limit = 3
	}
	if len(p.Tasks) == 0 || len(p.Tasks) > 128 || p.Limit < 1 || p.Limit > 8 {
		return nil, errors.New("Specify 1..128 tasks and a limit of 1..8")
	}
	for _, cost := range []*int{p.Startup, p.Merge} {
		if cost != nil && (*cost < 0 || *cost > 86400) {
			return nil, errors.New("Overhead must be between 0 and 86400 seconds")
		}
	}
	source := object{}
	for _, cost := range []struct {
		key      string
		given    **int
		measured *int
	}{{"startup_seconds", &p.Startup, measured.Startup}, {"merge_seconds", &p.Merge, measured.Merge}} {
		switch {
		case *cost.given != nil:
			source[cost.key] = "given"
		case cost.measured != nil:
			*cost.given = cost.measured
			source[cost.key] = "measured"
		default:
			source[cost.key] = "unknown"
		}
	}
	ids := map[string]bool{}
	sequential := 0
	known := true
	for _, t := range p.Tasks {
		if strings.TrimSpace(t.ID) == "" || ids[t.ID] || t.Seconds < 0 || t.Seconds > 86400 {
			return nil, errors.New("Each task needs a unique ID and 0..86400 seconds")
		}
		ids[t.ID] = true
		known = known && t.Seconds > 0
		sequential += t.Seconds
		for i, k := range t.Resources {
			if strings.TrimSpace(k) == "" || strings.HasPrefix(k, "/") || strings.Contains(k, "\\") || path.Clean(k) != k || k == ".." || strings.HasPrefix(k, "../") {
				return nil, fmt.Errorf("Use a canonical relative resource for %s", t.ID)
			}
			t.Resources[i] = strings.ToLower(k)
		}
	}
	for _, t := range p.Tasks {
		for _, id := range t.After {
			if !ids[id] {
				return nil, fmt.Errorf("Unknown dependency %s", id)
			}
		}
	}
	// Longest ready task stays local. Every extra seat must pay for itself
	// including startup and the coordinator's serial briefing and integration time.
	slices.SortStableFunc(p.Tasks, func(a, b workload) int { return b.Seconds - a.Seconds })
	done := map[string]bool{}
	waves := []object{}
	elapsed, extra := 0, 0
	for len(done) < len(p.Tasks) {
		var group []workload
		wall := 0
		for _, t := range p.Tasks {
			if done[t.ID] || len(group) == p.Limit || slices.ContainsFunc(t.After, func(k string) bool { return !done[k] }) {
				continue
			}
			if len(group) == 0 {
				group = append(group, t)
				wall = t.Seconds
				continue
			}
			if p.Startup == nil || p.Merge == nil || slices.ContainsFunc(group, func(prev workload) bool { return exclusive(t, prev) }) {
				continue
			}
			next := max(wall, t.Seconds+*p.Startup)
			if next-wall+*p.Merge >= t.Seconds {
				continue
			}
			wall = next
			group = append(group, t)
		}
		if len(group) == 0 {
			return nil, errors.New("Cyclic dependencies")
		}
		var delegated = []string{}
		for i, t := range group {
			done[t.ID] = true
			if i != 0 {
				delegated = append(delegated, t.ID)
				wall += *p.Merge
				extra++
			}
		}
		waves = append(waves, object{"local": group[0].ID, "parallel": delegated})
		elapsed += wall
	}
	out := object{"waves": waves, "extra_agents": extra, "direct_seconds": nil, "estimated_seconds": nil, "saved_seconds": nil, "overhead_known": p.Startup != nil && p.Merge != nil,
		"startup_seconds": nil, "merge_seconds": nil, "overhead_source": source}
	if p.Startup != nil {
		out["startup_seconds"] = *p.Startup
	}
	if p.Merge != nil {
		out["merge_seconds"] = *p.Merge
	}
	if source["startup_seconds"] != "given" || source["merge_seconds"] != "given" {
		out["measured_runs"] = object{"days": int(run.OverheadWindow / (24 * time.Hour)), "startup": measured.StartupSamples, "merge": measured.MergeSamples}
	}
	if known {
		out["direct_seconds"] = sequential
		out["estimated_seconds"] = elapsed
		out["saved_seconds"] = sequential - elapsed
	}
	return out, nil
}
