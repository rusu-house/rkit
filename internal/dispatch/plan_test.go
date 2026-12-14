package dispatch

import (
	"encoding/json"
	"math/rand"
	"rkit/internal/run"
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

func TestPlanProperties(t *testing.T) {
	rng := rand.New(rand.NewSource(123))
	for trial := 0; trial < 400; trial++ {
		start, merge := rng.Intn(90), rng.Intn(50)
		p := batchEstimate{Startup: &start, Merge: &merge, Limit: rng.Intn(8) + 1}
		all := map[string]workload{}
		for i := 0; i <= rng.Intn(20); i++ {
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
		for _, wave := range m["waves"].([]object) {
			group := append([]string{wave["local"].(string)}, wave["parallel"].([]string)...)
			if len(group) > p.Limit {
				t.Fatal(group)
			}
			for i, k := range group {
				if seen[k] {
					t.Fatal("duplicate", k)
				}
				for _, dep := range all[k].After {
					if !seen[dep] {
						t.Fatal("dependency", k)
					}
				}
				for _, other := range group[:i] {
					if exclusive(all[k], all[other]) {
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
	}
}
