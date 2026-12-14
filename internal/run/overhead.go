package run

import (
	"math"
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
	for _, dir := range runDirs(root) {
		r, err := readRun(dir)
		created := ParseTime(r["created_at"])
		if err != nil || mode(r) != "execution" || created.Before(since) {
			continue
		}
		s, err := status(dir)
		if err != nil || !plannedRoles[str(object(s["worker"])["role"])] {
			continue
		}
		up, in := runOverhead(created, events(dir))
		if up >= 0 {
			startup = append(startup, up)
		}
		if in >= 0 {
			merge = append(merge, in)
		}
	}
	return Overhead{Startup: medianSeconds(startup), Merge: medianSeconds(merge), StartupSamples: len(startup), MergeSamples: len(merge)}
}

func runOverhead(created time.Time, log []obj) (startup, merge float64) {
	startup, merge = -1, -1
	var reported time.Time
	for _, e := range log {
		at := ParseTime(e["at"])
		if at.IsZero() {
			continue
		}
		switch {
		case e["type"] == "worker.dispatch":
			if startup < 0 && object(e["worker"])["dispatch_phase"] == "assigned" {
				startup = max(0, at.Sub(created).Seconds())
			}
		case e["type"] == "run.transition" && strings.HasPrefix(str(e["actor"]), "worker:"):
			reported = time.Time{}
			if e["state"] == "blocked" && e["outcome"] == "done" {
				reported = at
			}
		case e["type"] == "run.transition" && e["state"] == "completed":
			if !reported.IsZero() {
				merge = max(0, at.Sub(reported).Seconds())
			}
			reported = time.Time{}
		}
	}
	return startup, merge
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
