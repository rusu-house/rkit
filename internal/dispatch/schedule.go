package dispatch

import (
	"errors"
	"math/bits"
	"slices"
	"strings"
)

type workWave struct {
	Local    string   `json:"local"`
	Parallel []string `json:"parallel"`
}

type schedule struct {
	waves          []workWave
	seconds, extra int
}

var errCycle = errors.New("Cyclic dependencies")

// Exact search visits at most 3^12 pairs of a remaining set and its next wave.
const exactPlanLimit = 12

func (p planRequest) schedule() (schedule, error) {
	slices.SortStableFunc(p.Tasks, func(a, b workload) int { return b.Seconds - a.Seconds })
	if len(p.Tasks) < 2 || p.Limit == 1 || p.Startup == nil || p.Merge == nil || p.Tasks[len(p.Tasks)-1].Seconds == 0 {
		return p.greedyWaves()
	}
	if len(p.Tasks) <= exactPlanLimit {
		return p.bestWaves()
	}
	stages := serialStages(p.Tasks)
	if len(stages) == 0 {
		return schedule{}, errCycle
	}
	var result schedule
	for _, stage := range stages {
		p.Tasks = stage
		solve := p.bestWaves
		if len(stage) > exactPlanLimit {
			solve = p.greedyWaves
		}
		part, err := solve()
		if err != nil {
			return schedule{}, err
		}
		result.waves = append(result.waves, part.waves...)
		result.seconds += part.seconds
		result.extra += part.extra
	}
	return result, nil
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

func (p planRequest) greedyWaves() (schedule, error) {
	var result schedule
	done := map[string]bool{}
	for len(done) < len(p.Tasks) {
		group, wall := p.nextWave(done)
		if len(group) == 0 {
			return schedule{}, errCycle
		}
		delegated := make([]string, 0, len(group)-1)
		for _, t := range group[1:] {
			delegated = append(delegated, t.ID)
			wall += *p.Merge
		}
		for _, t := range group {
			done[t.ID] = true
		}
		result.waves = append(result.waves, workWave{Local: group[0].ID, Parallel: delegated})
		result.seconds += wall
		result.extra += len(delegated)
	}
	return result, nil
}

// Longest ready task stays local. Every extra seat must pay for itself
// including startup and the coordinator's serial briefing and integration time.
func (p planRequest) nextWave(done map[string]bool) (group []workload, wall int) {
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

type waveCost struct{ seconds, extra, needs int }

// The bit at index i represents p.Tasks[i]. A zero cost marks an invalid group.
func (p planRequest) waveCosts() []waveCost {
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
	size := 1 << len(p.Tasks)
	waves := make([]waveCost, size)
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

	return waves
}

// bestWaves compares complete schedules. Waiting for a prerequisite can let
// two longer tasks share a later wave, avoiding an unnecessary handoff now.
func (p planRequest) bestWaves() (schedule, error) {
	waves := p.waveCosts()
	size := len(waves)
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
			return schedule{}, errCycle
		}
	}
	var result []workWave
	for left := size - 1; left != 0; left ^= best[left].first {
		names := []string{}
		for mask := best[left].first; mask != 0; mask &= mask - 1 {
			names = append(names, p.Tasks[bits.TrailingZeros(uint(mask))].ID)
		}
		result = append(result, workWave{Local: names[0], Parallel: names[1:]})
	}
	all := best[size-1]
	return schedule{waves: result, seconds: all.seconds, extra: all.extra}, nil
}
