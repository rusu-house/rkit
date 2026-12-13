package dispatch

import (
	"encoding/json"
	"math/rand"
	"testing"
)

func TestWorkerPlan(t *testing.T) {
	sample := func(tasks string) object {
		t.Helper()
		out, e := estimatePlan([]byte(`{"startup_seconds":12,"merge_seconds":8,"tasks":` + tasks + `}`))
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
		if _, e := estimatePlan([]byte(v)); e == nil {
			t.Fatal(v)
		}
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
		m, e := estimatePlan(data)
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
