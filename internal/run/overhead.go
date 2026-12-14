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
	overheadMaxSeconds = 86400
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
		var reported time.Time
		assigned := false
		for _, e := range events(dir) {
			at := ParseTime(e["at"])
			if at.IsZero() {
				continue
			}
			switch {
			case e["type"] == "worker.dispatch":
				if !assigned && object(e["worker"])["dispatch_phase"] == "assigned" {
					startup = append(startup, max(0, at.Sub(created).Seconds()))
					assigned = true
				}
			case e["type"] == "run.transition" && strings.HasPrefix(str(e["actor"]), "worker:"):
				reported = time.Time{}
				if e["state"] == "blocked" && e["outcome"] == "done" {
					reported = at
				}
			case e["type"] == "run.transition" && e["state"] == "completed":
				if !reported.IsZero() {
					merge = append(merge, max(0, at.Sub(reported).Seconds()))
				}
				reported = time.Time{}
			}
		}
	}
	return Overhead{Startup: medianSeconds(startup), Merge: medianSeconds(merge), StartupSamples: len(startup), MergeSamples: len(merge)}
}

func medianSeconds(list []float64) *int {
	n := len(list)
	if n < overheadMinSamples {
		return nil
	}
	sort.Float64s(list)
	m := min(overheadMaxSeconds, int(math.Round((list[(n-1)/2]+list[n/2])/2)))
	return &m
}
