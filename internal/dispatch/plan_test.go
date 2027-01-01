package dispatch

import (
	"encoding/json"
	"math/rand"
	"rkit/internal/core"
	"rkit/internal/run"
	"slices"
	"strings"
	"testing"
)

func mustEstimate(t *testing.T, input string, measured run.Overhead) *planEstimate {
	t.Helper()
	plan, err := estimatePlan([]byte(input), measured)
	if err != nil {
		t.Fatalf("invalid estimate for %s: %v", input, err)
	}
	return plan
}

func TestWorkerPlan(t *testing.T) {
	for _, v := range []string{
		`[{"id":"a","seconds":10,"resources":[]},{"id":"b","seconds":10,"resources":[]}]`,
		`[{"id":"a","seconds":60,"resources":["UI"]},{"id":"b","seconds":60,"resources":["ui/src"]}]`,
		`[{"id":"a","seconds":60,"resources":[]},{"id":"b","seconds":60,"resources":[],"after":["a"]}]`,
		`[{"id":"a","seconds":60},{"id":"b","seconds":60,"resources":[]}]`,
	} {
		m := mustEstimate(t, `{"startup_seconds":12,"merge_seconds":8,"tasks":`+v+`}`, run.Overhead{})
		if m.ExtraAgents != 0 {
			t.Fatalf("unexpected handoff for %s: %v", v, m.Waves)
		}
	}
	for _, v := range []string{`{"tasks":[{"id":"a","after":["a"]}]}`, `{"tasks":[{"id":"a","after":["b"]}]}`, `{"tasks":[{"id":"a","resources":["../x"]}]}`, `{"tasks":[{"id":"a"},{"id":"a"}]}`} {
		if _, e := estimatePlan([]byte(v), run.Overhead{}); e == nil {
			t.Fatal(v)
		}
	}
}

func TestWorkerPlanMeasuredOverhead(t *testing.T) {
	startup, merge := 12, 8
	measured := run.Overhead{Startup: &startup, Merge: &merge, StartupSamples: 9, MergeSamples: 7}
	tasks := `"tasks":[{"id":"a","seconds":90,"resources":[]},{"id":"b","seconds":65,"resources":[]},{"id":"c","seconds":90,"after":["a","b"],"resources":[]}]`
	plan := func(head string, o run.Overhead) *planEstimate {
		t.Helper()
		return mustEstimate(t, `{`+head+tasks+`}`, o)
	}
	m := plan(``, measured)
	if m.Saved == nil || *m.Saved != 57 || m.ExtraAgents != 1 || !m.OverheadKnown || m.Startup == nil || *m.Startup != 12 || m.Merge == nil || *m.Merge != 8 {
		t.Fatal(core.Compact(m))
	}
	if m.OverheadSource != (overheadSource{Startup: "measured", Merge: "measured"}) {
		t.Fatal(m.OverheadSource)
	}
	if m.MeasuredRuns == nil || *m.MeasuredRuns != (overheadSamples{Days: 30, Startup: 9, Merge: 7}) {
		t.Fatal(m.MeasuredRuns)
	}
	m = plan(`"startup_seconds":40,`, measured)
	if m.OverheadSource != (overheadSource{Startup: "given", Merge: "measured"}) || m.Startup == nil || *m.Startup != 40 {
		t.Fatal(core.Compact(m))
	}
	m = plan(`"startup_seconds":12,"merge_seconds":8,`, measured)
	if m.Saved == nil || *m.Saved != 57 || m.ExtraAgents != 1 || strings.Contains(core.Compact(m), `"measured_runs"`) {
		t.Fatalf("expected supplied costs only and 57 seconds saved: %s", core.Compact(m))
	}
	m = plan(``, run.Overhead{StartupSamples: 2})
	if m.ExtraAgents != 0 || m.OverheadKnown || m.OverheadSource.Merge != "unknown" {
		t.Fatal(core.Compact(m))
	}
}

func TestSerialPlanTotals(t *testing.T) {
	for _, tc := range []struct {
		name, costs, duration, totals string
	}{
		{"unknown time", `"startup_seconds":0,"merge_seconds":0,`, "0", `[null,null,null]`},
		{"unknown overhead", "", "10", `[20,20,0]`},
		{"no savings", `"startup_seconds":10,"merge_seconds":0,`, "10", `[20,20,0]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := `{` + tc.costs + `"tasks":[{"id":"one","seconds":10,"resources":[]},{"id":"two","seconds":` + tc.duration + `,"resources":[]}]}`
			plan := mustEstimate(t, data, run.Overhead{})
			var result map[string]json.RawMessage
			if err := json.Unmarshal([]byte(core.Compact(plan)), &result); err != nil {
				t.Fatal(err)
			}
			totals := "[" + string(result["direct_seconds"]) + "," + string(result["estimated_seconds"]) + "," + string(result["saved_seconds"]) + "]"
			if totals != tc.totals || string(result["waves"]) != `[{"local":"one","parallel":[]},{"local":"two","parallel":[]}]` {
				t.Fatalf("unexpected plan: %s", core.Compact(plan))
			}
		})
	}
}

func TestPlanProperties(t *testing.T) {
	rng := rand.New(rand.NewSource(123))
	for range 400 {
		start, merge := rng.Intn(90), rng.Intn(50)
		p := planRequest{Startup: &start, Merge: &merge, Limit: rng.Intn(8) + 1}
		all := map[string]workload{}
		for i := range 1 + rng.Intn(32) {
			task := workload{ID: string(rune('a' + i)), Seconds: 1 + rng.Intn(600), Resources: []string{string(rune('A' + rng.Intn(5)))}}
			if i > 0 && rng.Intn(2) == 0 {
				task.After = []string{p.Tasks[rng.Intn(i)].ID}
			}
			p.Tasks = append(p.Tasks, task)
			all[task.ID] = task
		}
		m := mustEstimate(t, core.Compact(p), run.Overhead{})
		if m.Elapsed == nil || m.Direct == nil || *m.Elapsed > *m.Direct {
			t.Fatalf("expected at most the direct cost: %s", core.Compact(m))
		}
		seen := map[string]bool{}
		total, handoffs := 0, 0
		for _, wave := range m.Waves {
			group := append([]string{wave.Local}, wave.Parallel...)
			wall := all[group[0]].Seconds
			for _, id := range group[1:] {
				wall = max(wall, start+all[id].Seconds)
			}
			total += wall + merge*(len(group)-1)
			handoffs += len(group) - 1
			if len(group) > p.Limit {
				t.Fatal(group)
			}
			for i, k := range group {
				if _, ok := all[k]; !ok {
					t.Fatal("unknown task", k)
				}
				if seen[k] || slices.Contains(group[:i], k) {
					t.Fatal("duplicate", k)
				}
				for _, dep := range all[k].After {
					if !seen[dep] {
						t.Fatal("dependency", k)
					}
				}
				for _, other := range group[:i] {
					// Generated tasks each use one resource, named by one letter.
					if all[k].Resources[0] == all[other].Resources[0] {
						t.Fatal("overlap", group)
					}
				}
			}
			for _, k := range group {
				seen[k] = true
			}
		}
		if len(seen) != len(all) {
			t.Fatal("missing work")
		}
		if *m.Elapsed != total || m.ExtraAgents != handoffs {
			t.Fatal("estimate differs from returned schedule", m)
		}
	}
}

func TestWorkerPlanAccountsForLaterWaves(t *testing.T) {
	cases := []struct {
		name, input       string
		seconds, handoffs int
	}{
		{"wait for the short prerequisite", `{"startup_seconds":10,"merge_seconds":60,"tasks":[
			{"id":"schema","seconds":360,"resources":["ui"]},
			{"id":"report","seconds":870,"resources":["report"]},
			{"id":"form","seconds":840,"after":["schema"],"resources":["ui"]}]}`, 1290, 1},
		{"share the same startup delay", `{"startup_seconds":30,"merge_seconds":10,"tasks":[
			{"id":"a","seconds":40,"resources":[]},{"id":"b","seconds":40,"resources":[]},
			{"id":"c","seconds":40,"resources":[]}]}`, 90, 2},
		{"skip a handoff with no benefit", `{"startup_seconds":30,"merge_seconds":10,"tasks":[
			{"id":"a","seconds":40,"resources":[]},{"id":"b","seconds":40,"resources":[]}]}`, 80, 0},
		// Pairing schema with report takes 10 + 4 + 4 seconds.
		// Delaying report to run with both remaining tasks takes 6 + 12,
		// with one additional handoff.
		{"fewer handoffs over multiple waves", `{"startup_seconds":2,"merge_seconds":3,"limit":3,"tasks":[
			{"id":"schema","seconds":6,"resources":["db"]},
			{"id":"report","seconds":5,"resources":[]},
			{"id":"index","seconds":4,"resources":["db"]},
			{"id":"form","seconds":4,"after":["schema"],"resources":[]}]}`, 18, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := mustEstimate(t, c.input, run.Overhead{})
			if got.Elapsed == nil || *got.Elapsed != c.seconds || got.ExtraAgents != c.handoffs {
				t.Fatalf("want %d seconds, %d handoffs: %s", c.seconds, c.handoffs, core.Compact(got))
			}
		})
	}
	cycle := `{"startup_seconds":0,"merge_seconds":0,"tasks":[
		{"id":"a","seconds":1,"after":["b"],"resources":[]},
		{"id":"b","seconds":1,"after":["a"],"resources":[]}]}`
	if _, err := estimatePlan([]byte(cycle), run.Overhead{}); err == nil {
		t.Fatal("accepted cyclic dependencies")
	}
}

// Each release waits for all of the preceding release. A report can run
// alongside design or implementation. The final checks run alone.
func releasePlan(sizes ...int) planRequest {
	start, merge := 10, 60
	p := planRequest{Startup: &start, Merge: &merge, Limit: 2}
	var prior []string
	for stage, size := range sizes {
		id := string(rune('a' + stage))
		p.Tasks = append(p.Tasks,
			workload{ID: id + "-form", Seconds: 840, Resources: []string{"ui"}, After: []string{id + "-design"}},
			workload{ID: id + "-design", Seconds: 360, After: prior, Resources: []string{"ui"}},
			workload{ID: id + "-report", Seconds: 870, After: prior, Resources: []string{}},
		)
		prior = []string{id + "-form", id + "-report"}
		for i := range size - 3 {
			check := id + "-check-" + string(rune('a'+i))
			p.Tasks = append(p.Tasks, workload{ID: check, Seconds: 1, After: []string{id + "-form"}})
			prior = append(prior, check)
		}
	}
	return p
}

func TestWorkerPlanSizeBoundary(t *testing.T) {
	for _, test := range []struct{ size, seconds int }{{12, 1290 + 9}, {13, 1770 + 10}} {
		got, err := releasePlan(test.size).schedule()
		if err != nil || len(got.waves) != test.size-1 || got.seconds != test.seconds || got.extra != 1 {
			t.Fatal(test.size, got, err)
		}
	}
}

func TestWorkerPlanSerialStages(t *testing.T) {
	p := releasePlan(3, 3, 3, 3, 3)
	got, err := p.schedule()
	if err != nil || got.seconds != 5*1290 || got.extra != 5 || len(got.waves) != 10 {
		t.Fatal(got, err)
	}
	for i, id := range []string{"a", "b", "c", "d", "e"} {
		first, second := got.waves[2*i], got.waves[2*i+1]
		if first.Local != id+"-design" || len(first.Parallel) != 0 || second.Local != id+"-report" || !slices.Equal(second.Parallel, []string{id + "-form"}) {
			t.Fatal(id, first, second)
		}
	}
	// A cycle must fail the whole plan even after a valid first stage.
	p.Tasks = append(p.Tasks, workload{ID: "loop", Seconds: 1, After: []string{"loop", "e-report"}})
	if _, err := p.schedule(); err == nil {
		t.Fatal("accepted a cycle in a later stage")
	}
}

func TestWorkerPlanMixedStageSizes(t *testing.T) {
	got, err := releasePlan(12, 13, 3).schedule()
	if err != nil || len(got.waves) != 25 || got.seconds != (1290+9)+(1770+10)+1290 || got.extra != 3 {
		t.Fatal(got, err)
	}
	// Only the middle stage should pair the report with design instead of implementation.
	for i, want := range map[int]string{1: "a-form", 11: "b-design", 24: "c-form"} {
		if !slices.Equal(got.waves[i].Parallel, []string{want}) {
			t.Fatal(i, got.waves[i])
		}
	}
}

func TestSerialStagesKeepIndependentWorkTogether(t *testing.T) {
	// b is still independent of d even though it was ready before c.
	// Only e must wait for both branches. Input order is deliberately mixed.
	after := []string{"d", "b"}
	tasks := []workload{
		{ID: "d", After: []string{"c"}},
		{ID: "e", After: after},
		{ID: "b"},
		{ID: "c", After: []string{"a"}},
		{ID: "a"},
	}
	stages := serialStages(tasks)
	if len(stages) != 2 || len(stages[0]) != 4 || len(stages[1]) != 1 ||
		stages[1][0].ID != "e" || len(stages[1][0].After) != 0 {
		t.Fatal(stages)
	}
	if after[0] != "d" || after[1] != "b" || stages[0][0].ID != "d" || stages[0][0].After[0] != "c" {
		t.Fatal("dependency or task order changed", tasks, stages)
	}
}
