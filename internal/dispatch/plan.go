package dispatch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"os"
	"path"
	"rkit/internal/args"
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
		f, e := os.Open(parsed.Pos[0])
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
	p, err := decodePlan(data)
	if err != nil {
		return nil, err
	}
	source := p.fillOverhead(measured)
	waves, elapsed, extra, err := p.schedule()
	if err != nil {
		return nil, err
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
	sequential := 0
	for _, t := range p.Tasks {
		if t.Seconds == 0 {
			return out, nil
		}
		sequential += t.Seconds
	}
	out["direct_seconds"] = sequential
	out["estimated_seconds"] = elapsed
	out["saved_seconds"] = sequential - elapsed
	return out, nil
}

func decodePlan(data []byte) (batchEstimate, error) {
	var p batchEstimate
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

// fillOverhead prefers costs supplied with the plan over measured ones.
func (p *batchEstimate) fillOverhead(measured run.Overhead) object {
	choose := func(given **int, measured *int) string {
		switch {
		case *given != nil:
			return "given"
		case measured != nil:
			*given = measured
			return "measured"
		}
		return "unknown"
	}
	return object{"startup_seconds": choose(&p.Startup, measured.Startup), "merge_seconds": choose(&p.Merge, measured.Merge)}
}

// Exact search visits at most 3^12 pairs of a remaining set and its next wave.
const exactPlanLimit = 12

func (p batchEstimate) schedule() (waves []object, elapsed, extra int, err error) {
	slices.SortStableFunc(p.Tasks, func(a, b workload) int { return b.Seconds - a.Seconds })
	if len(p.Tasks) < 2 || p.Limit == 1 || p.Startup == nil || p.Merge == nil || p.Tasks[len(p.Tasks)-1].Seconds == 0 {
		return p.greedyWaves()
	}
	stages := [][]workload{p.Tasks}
	if len(p.Tasks) > exactPlanLimit {
		stages = serialStages(p.Tasks)
		if len(stages) == 0 {
			return nil, 0, 0, errors.New("Cyclic dependencies")
		}
	}
	for _, stage := range stages {
		p.Tasks = stage
		solve := p.bestWaves
		if len(stage) > exactPlanLimit {
			solve = p.greedyWaves
		}
		next, seconds, handoffs, err := solve()
		if err != nil {
			return nil, 0, 0, err
		}
		waves = append(waves, next...)
		elapsed += seconds
		extra += handoffs
	}
	return waves, elapsed, extra, nil
}

// A new stage is safe only if every remaining task must wait for all prior
// work. Every remaining task is ready or depends on a ready task. Every
// finished task is a leaf of the finished graph or a prerequisite of one.
func serialStages(tasks []workload) [][]workload {
	stage := make(map[string]int, len(tasks))
	leaves := map[string]bool{}
	count := 0
	for len(stage) < len(tasks) {
		var ready []workload
		separate := true
		for _, t := range tasks {
			if stage[t.ID] != 0 || slices.ContainsFunc(t.After, func(id string) bool { return stage[id] == 0 }) {
				continue
			}
			ready = append(ready, t)
			for id := range leaves {
				if !slices.Contains(t.After, id) {
					separate = false
					break
				}
			}
		}
		if len(ready) == 0 {
			return nil
		}
		if separate {
			count++
		}
		for _, t := range ready {
			stage[t.ID] = count
			leaves[t.ID] = true
			for _, id := range t.After {
				delete(leaves, id)
			}
		}
	}
	// Keep the longest tasks first. Prerequisites in earlier stages are met.
	parts := make([][]workload, count)
	for _, t := range tasks {
		k := stage[t.ID]
		t.After = slices.DeleteFunc(slices.Clone(t.After), func(id string) bool { return stage[id] < k })
		parts[k-1] = append(parts[k-1], t)
	}
	return parts
}

func (p batchEstimate) greedyWaves() (waves []object, elapsed, extra int, err error) {
	done := map[string]bool{}
	for len(done) < len(p.Tasks) {
		group, wall := p.nextWave(done)
		if len(group) == 0 {
			return nil, 0, 0, errors.New("Cyclic dependencies")
		}
		delegated := []string{}
		for _, t := range group[1:] {
			delegated = append(delegated, t.ID)
			wall += *p.Merge
		}
		for _, t := range group {
			done[t.ID] = true
		}
		waves = append(waves, object{"local": group[0].ID, "parallel": delegated})
		elapsed += wall
		extra += len(delegated)
	}
	return waves, elapsed, extra, nil
}

// bestWaves compares complete schedules. Waiting for a prerequisite can let
// two longer tasks share a later wave, avoiding an unnecessary handoff now.
func (p batchEstimate) bestWaves() ([]object, int, int, error) {
	ids := map[string]int{}
	for i, t := range p.Tasks {
		ids[t.ID] = 1 << i
	}
	needs, clashes := make([]int, len(p.Tasks)), make([]int, len(p.Tasks))
	for i, t := range p.Tasks {
		for _, dep := range t.After {
			needs[i] |= ids[dep]
		}
		for j, other := range p.Tasks[:i] {
			if exclusive(t, other) {
				clashes[i] |= 1 << j
			}
		}
	}

	// Tasks are sorted longest first. Keeping the longest local minimizes
	// the time of a wave because only the other tasks pay startup time.
	type wave struct{ seconds, extra, needs int }
	size := 1 << len(p.Tasks)
	waves := make([]wave, size)
	for group := 1; group < size; group++ {
		i := bits.Len(uint(group)) - 1
		rest := group ^ (1 << i)
		t, w := p.Tasks[i], waves[rest]
		if rest == 0 {
			w.seconds = t.Seconds
		} else {
			if w.seconds == 0 || w.extra+1 >= p.Limit || clashes[i]&rest != 0 {
				continue
			}
			// Each additional worker starts with the same delay, while
			// handoffs add up. Later additions are no longer than the first.
			if w.extra == 0 {
				w.seconds = max(w.seconds, t.Seconds+*p.Startup)
			}
			w.seconds += *p.Merge
			w.extra++
		}
		w.needs |= needs[i]
		waves[group] = w
	}

	type plan struct{ seconds, extra, first int }
	best := make([]plan, size)
	for left := 1; left < size; left++ {
		for group := left; group != 0; group = (group - 1) & left {
			w := waves[group]
			if w.seconds == 0 || w.needs&left != 0 {
				continue
			}
			tail, old := best[left^group], best[left]
			seconds, extra := w.seconds+tail.seconds, w.extra+tail.extra
			// Groups are enumerated in descending order. On a full tie
			// keep the group with the smaller mask.
			if old.first == 0 || seconds < old.seconds || seconds == old.seconds && extra <= old.extra {
				best[left] = plan{seconds, extra, group}
			}
		}
		if best[left].first == 0 {
			return nil, 0, 0, errors.New("Cyclic dependencies")
		}
	}
	var result []object
	for left := size - 1; left != 0; left ^= best[left].first {
		names := []string{}
		for mask := best[left].first; mask != 0; mask &= mask - 1 {
			names = append(names, p.Tasks[bits.TrailingZeros(uint(mask))].ID)
		}
		result = append(result, object{"local": names[0], "parallel": names[1:]})
	}
	all := best[size-1]
	return result, all.seconds, all.extra, nil
}

// Longest ready task stays local. Every extra seat must pay for itself
// including startup and the coordinator's serial briefing and integration time.
func (p batchEstimate) nextWave(done map[string]bool) (group []workload, wall int) {
	for _, t := range p.Tasks {
		if done[t.ID] || len(group) == p.Limit || slices.ContainsFunc(t.After, func(k string) bool { return !done[k] }) {
			continue
		}
		if len(group) == 0 {
			group, wall = []workload{t}, t.Seconds
			continue
		}
		if p.Startup == nil || p.Merge == nil || slices.ContainsFunc(group, func(prev workload) bool { return exclusive(t, prev) }) {
			continue
		}
		next := max(wall, t.Seconds+*p.Startup)
		if next-wall+*p.Merge < t.Seconds {
			group, wall = append(group, t), next
		}
	}
	return group, wall
}
