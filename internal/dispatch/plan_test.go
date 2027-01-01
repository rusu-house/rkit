package dispatch

import (
	"encoding/json"
	"math/rand"
	"rkit/internal/core"
	"rkit/internal/run"
	"slices"
	"testing"
)

func TestWorkerPlan(t *testing.T) {
	sample := func(tasks string) object {
		t.Helper()
		out, e := estimatePlan([]byte(`{"startup_seconds":12,"merge_seconds":8,"tasks":`+tasks+`}`), run.Overhead{})
		if e != nil {
			t.Fatal(e)
		}
		return out
	}
	for _, v := range []string{
		`[{"id":"a","seconds":10,"resources":[]},{"id":"b","seconds":10,"resources":[]}]`,
		`[{"id":"a","seconds":60,"resources":["UI"]},{"id":"b","seconds":60,"resources":["ui/src"]}]`,
		`[{"id":"a","seconds":60,"resources":[]},{"id":"b","seconds":60,"resources":[],"after":["a"]}]`,
		`[{"id":"a","seconds":60},{"id":"b","seconds":60,"resources":[]}]`,
	} {
		if m := sample(v); m["extra_agents"] != 0 {
			t.Fatal(m)
		}
	}
	m := sample(`[{"id":"a","seconds":90,"resources":[]},{"id":"b","seconds":65,"resources":[]},{"id":"c","seconds":90,"after":["a","b"],"resources":[]}]`)
	if m["saved_seconds"] != 57 || m["extra_agents"] != 1 {
		t.Fatal(m)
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
	plan := func(head string, o run.Overhead) object {
		t.Helper()
		out, e := estimatePlan([]byte(`{`+head+tasks+`}`), o)
		if e != nil {
			t.Fatal(e)
		}
		return out
	}
	m := plan(``, measured)
	if m["saved_seconds"] != 57 || m["extra_agents"] != 1 || m["overhead_known"] != true || m["startup_seconds"] != 12 || m["merge_seconds"] != 8 {
		t.Fatal(m)
	}
	if src := m["overhead_source"].(object); src["startup_seconds"] != "measured" || src["merge_seconds"] != "measured" {
		t.Fatal(src)
	}
	if runs := m["measured_runs"].(object); runs["days"] != 30 || runs["startup"] != 9 || runs["merge"] != 7 {
		t.Fatal(runs)
	}
	m = plan(`"startup_seconds":40,`, measured)
	if src := m["overhead_source"].(object); src["startup_seconds"] != "given" || src["merge_seconds"] != "measured" || m["startup_seconds"] != 40 {
		t.Fatal(m)
	}
	m = plan(`"startup_seconds":12,"merge_seconds":8,`, measured)
	if _, shown := m["measured_runs"]; shown {
		t.Fatal("measured_runs is noise when the request gave both values", m)
	}
	m = plan(``, run.Overhead{StartupSamples: 2})
	if m["extra_agents"] != 0 || m["overhead_known"] != false || m["overhead_source"].(object)["merge_seconds"] != "unknown" {
		t.Fatal(m)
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
			plan, err := estimatePlan([]byte(data), run.Overhead{})
			if err != nil {
				t.Fatal(err)
			}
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
		p := batchEstimate{Startup: &start, Merge: &merge, Limit: rng.Intn(8) + 1}
		all := map[string]workload{}
		for i := range 1 + rng.Intn(32) {
			task := workload{ID: string(rune('a' + i)), Seconds: 1 + rng.Intn(600), Resources: []string{string(rune('A' + rng.Intn(5)))}}
			if i > 0 && rng.Intn(2) == 0 {
				task.After = []string{p.Tasks[rng.Intn(i)].ID}
			}
			p.Tasks = append(p.Tasks, task)
			all[task.ID] = task
		}
		data, _ := json.Marshal(p)
		m, e := estimatePlan(data, run.Overhead{})
		if e != nil || m["estimated_seconds"].(int) > m["direct_seconds"].(int) {
			t.Fatal(m, e)
		}
		seen := map[string]bool{}
		total, handoffs := 0, 0
		for _, wave := range m["waves"].([]object) {
			group := append([]string{wave["local"].(string)}, wave["parallel"].([]string)...)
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
		if m["estimated_seconds"] != total || m["extra_agents"] != handoffs {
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
		{"fewer handoffs over multiple waves", `{"startup_seconds":10,"merge_seconds":30,"limit":2,"tasks":[
			{"id":"a","seconds":210,"resources":["report"]},
			{"id":"b","seconds":330,"resources":["lib/io"],"after":["a"]},
			{"id":"c","seconds":450,"resources":["test"],"after":["a","b"]},
			{"id":"d","seconds":270,"resources":["lib/io"],"after":["a"]},
			{"id":"e","seconds":660,"resources":["lib/io"]}]}`, 1500, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := estimatePlan([]byte(c.input), run.Overhead{})
			if err != nil || got["estimated_seconds"] != c.seconds || got["extra_agents"] != c.handoffs {
				t.Fatal(got, err)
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

func TestWorkerPlanSizeBoundary(t *testing.T) {
	start, merge := 10, 60
	p := batchEstimate{Startup: &start, Merge: &merge, Limit: 2, Tasks: []workload{
		{ID: "design", Seconds: 360, Resources: []string{"ui"}},
		{ID: "report", Seconds: 870, Resources: []string{}},
		{ID: "form", Seconds: 840, Resources: []string{"ui"}, After: []string{"design"}},
	}}
	// The final tasks have unknown resources and must each run alone.
	for i := 0; i < 10; i++ {
		p.Tasks = append(p.Tasks, workload{ID: string(rune('a' + i)), Seconds: 1, After: []string{"form"}})
	}
	for _, test := range []struct{ size, seconds int }{{12, 1290 + 9}, {13, 1770 + 10}} {
		q := p
		q.Tasks = append([]workload(nil), p.Tasks[:test.size]...)
		waves, seconds, handoffs, err := q.schedule()
		if err != nil || len(waves) != test.size-1 || seconds != test.seconds || handoffs != 1 {
			t.Fatal(test.size, waves, seconds, handoffs, err)
		}
	}
}

func TestWorkerPlanSerialStages(t *testing.T) {
	start, merge := 10, 60
	p := batchEstimate{Startup: &start, Merge: &merge, Limit: 2}
	// Each release depends on both files from the preceding release.
	// Inside a release, holding the report for the implementation is faster.
	var previous []string
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		p.Tasks = append(p.Tasks,
			workload{ID: id + "-form", Seconds: 840, Resources: []string{"ui"}, After: []string{id + "-design"}},
			workload{ID: id + "-design", Seconds: 360, Resources: []string{"ui"}, After: previous},
			workload{ID: id + "-report", Seconds: 870, Resources: []string{"report"}, After: previous})
		previous = []string{id + "-form", id + "-report"}
	}
	waves, elapsed, extra, err := p.schedule()
	if err != nil || elapsed != 5*1290 || extra != 5 || len(waves) != 10 {
		t.Fatal(waves, elapsed, extra, err)
	}
	for i, id := range []string{"a", "b", "c", "d", "e"} {
		first, second := waves[2*i], waves[2*i+1]
		parallel := second["parallel"].([]string)
		if first["local"] != id+"-design" || len(first["parallel"].([]string)) != 0 ||
			second["local"] != id+"-report" || len(parallel) != 1 || parallel[0] != id+"-form" {
			t.Fatal(id, first, second)
		}
	}
	// A cycle must fail the whole plan even after a valid first stage.
	p.Tasks = append(p.Tasks, workload{ID: "loop", Seconds: 1, After: []string{"loop", "e-report"}})
	if _, _, _, err := p.schedule(); err == nil {
		t.Fatal("accepted a cycle in a later stage")
	}
}

func TestWorkerPlanMixedStageSizes(t *testing.T) {
	start, merge := 10, 60
	p := batchEstimate{Startup: &start, Merge: &merge, Limit: 2}
	var prior []string
	addStage := func(id string, size int) {
		p.Tasks = append(p.Tasks,
			workload{ID: id + "-design", Seconds: 360, After: prior, Resources: []string{"ui"}},
			workload{ID: id + "-report", Seconds: 870, After: prior, Resources: []string{}},
			workload{ID: id + "-form", Seconds: 840, After: []string{id + "-design"}, Resources: []string{"ui"}})
		prior = []string{id + "-form", id + "-report"}
		// Each final check runs alone. The report is independent of them all.
		for i := 0; i < size-3; i++ {
			check := id + "-check-" + string(rune('a'+i))
			p.Tasks = append(p.Tasks, workload{ID: check, Seconds: 1, After: []string{id + "-form"}})
			prior = append(prior, check)
		}
	}
	addStage("a", 12)
	addStage("b", 13)
	addStage("c", 3)
	waves, elapsed, extra, err := p.schedule()
	if err != nil || len(waves) != 25 || elapsed != (1290+9)+(1770+10)+1290 || extra != 3 {
		t.Fatal(waves, elapsed, extra, err)
	}
	// Only the middle stage should pair the report with design instead of implementation.
	for i, want := range map[int]string{1: "a-form", 11: "b-design", 24: "c-form"} {
		if parallel := waves[i]["parallel"].([]string); len(parallel) != 1 || parallel[0] != want {
			t.Fatal(i, waves[i])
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
