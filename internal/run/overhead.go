package run

import (
	"math"
	"rkit/internal/core"
	"sort"
	"strings"
	"time"
)

type Overhead struct {
	Startup, Merge               *int
	StartupSamples, MergeSamples int
}

const (
	OverheadWindow     = 30 * 24 * time.Hour
	overheadMinSamples = 5
)

var plannedRoles = map[string]bool{"implementer": true, "migrator": true, "investigator": true, "planner": true, "integrator": true}

func MeasureOverhead(root string, since time.Time) Overhead {
	var startup, merge []float64
	now := time.Now()
	for _, dir := range runDirs(root) {
		r, err := Spec(dir)
		created := ParseTime(r["created_at"])
		if err != nil || mode(r) != "execution" || created.Before(since) || created.After(now) {
			continue
		}
		s, err := Status(dir)
		if err != nil || !plannedRoles[core.Str(core.Obj(s["worker"])["role"])] {
			continue
		}
		launch, own := runOverhead(created, events(dir))
		if launch >= 0 {
			startup = append(startup, launch)
		}
		if own >= 0 {
			merge = append(merge, own)
		}
	}
	return Overhead{Startup: medianSeconds(startup), Merge: medianSeconds(merge), StartupSamples: len(startup), MergeSamples: len(merge)}
}

func runOverhead(created time.Time, log []object) (startup, merge float64) {
	startup, integration := -1.0, -1.0
	var dispatched, reported time.Time
	assigned := false
	for _, e := range log {
		at := ParseTime(e["at"])
		if at.IsZero() {
			continue
		}
		switch {
		case e["type"] == "worker.dispatch":
			if dispatched.IsZero() {
				dispatched = at
			}
			if !assigned && core.Obj(e["worker"])["dispatch_phase"] == "assigned" {
				assigned = true
				startup = elapsedSeconds(dispatched, at)
			}
		case e["type"] == "run.transition" && strings.HasPrefix(core.Str(e["actor"]), "worker:"):
			reported = time.Time{}
			if e["state"] == "blocked" && e["outcome"] == "done" {
				reported = at
			}
		case e["type"] == "run.transition" && e["state"] == "completed":
			if !reported.IsZero() {
				integration = elapsedSeconds(reported, at)
			}
			reported = time.Time{}
		}
	}
	briefing := elapsedSeconds(created, dispatched)
	if dispatched.IsZero() || briefing < 0 || integration < 0 {
		return startup, -1
	}
	return startup, briefing + integration
}

func elapsedSeconds(from, to time.Time) float64 {
	if d := to.Sub(from).Seconds(); d >= 0 {
		return d
	}
	return -1
}

func medianSeconds(list []float64) *int {
	n := len(list)
	if n < overheadMinSamples {
		return nil
	}
	sort.Float64s(list)
	m := int(math.Round((list[(n-1)/2] + list[n/2]) / 2))
	return &m
}
