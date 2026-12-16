package run

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeRun(t *testing.T, root, name string, run, status object, log []object) {
	t.Helper()
	dir := filepath.Join(root, "runs", "ledger", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for file, record := range map[string]object{"run.json": run, "status.json": status} {
		data, _ := json.Marshal(record)
		if err := os.WriteFile(filepath.Join(dir, file), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var lines []string
	for _, e := range log {
		data, _ := json.Marshal(e)
		lines = append(lines, string(data))
	}
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func shownOverhead(o Overhead) string {
	value := func(p *int) string {
		if p == nil {
			return "unknown"
		}
		return fmt.Sprint(*p)
	}
	return fmt.Sprintf("startup=%s (%d runs) merge=%s (%d runs)", value(o.Startup), o.StartupSamples, value(o.Merge), o.MergeSamples)
}

func TestRunOverhead(t *testing.T) {
	created := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Second)
	at := func(seconds int) string { return stamp(created.Add(time.Duration(seconds) * time.Second)) }
	dispatch := func(phase string, seconds int) object {
		return object{"type": "worker.dispatch", "actor": "hook", "worker": object{"dispatch_phase": phase}, "at": at(seconds)}
	}
	worker := func(state, outcome string, seconds int) object {
		return object{"type": "run.transition", "state": state, "outcome": outcome, "actor": "worker:implementer", "at": at(seconds)}
	}
	completed := func(seconds int) object {
		return object{"type": "run.transition", "state": "completed", "actor": "coordinator", "at": at(seconds)}
	}
	for name, c := range map[string]struct {
		log            []object
		startup, merge float64
	}{
		"startup ends at the first assignment":                    {[]object{dispatch("pane-created", 5), dispatch("started", 7), dispatch("assigned", 17), dispatch("assigned", 390)}, 12, -1},
		"the coordinator briefs, then integrates the last report": {[]object{dispatch("pane-created", 5), dispatch("assigned", 17), worker("blocked", "done", 100), worker("running", "", 400), worker("blocked", "done", 500), completed(533)}, 12, 38},
		"an unfinished report stops the clock":                    {[]object{dispatch("pane-created", 5), dispatch("assigned", 17), worker("blocked", "done", 100), worker("blocked", "partial", 150), completed(4000)}, 12, -1},
		"a reopened run keeps its last integration":               {[]object{dispatch("pane-created", 5), dispatch("assigned", 17), worker("blocked", "done", 100), completed(130), worker("running", "", 400), worker("blocked", "done", 500), completed(533)}, 12, 38},
		"a run never assigned still costs the coordinator":        {[]object{dispatch("pane-created", 5), worker("blocked", "done", 100), completed(130)}, -1, 35},
		"steps in the same second count as zero":                  {[]object{dispatch("assigned", 0), worker("blocked", "done", 100), completed(100)}, 0, 0},
		"an assignment before its dispatch is dropped":            {[]object{dispatch("pane-created", 20), dispatch("assigned", 10), worker("blocked", "done", 100), completed(130)}, -1, 50},
		"a completion before its report is dropped":               {[]object{dispatch("pane-created", 5), dispatch("assigned", 17), worker("blocked", "done", 100), completed(90)}, 12, -1},
		"an out-of-order last integration drops the earlier one":  {[]object{dispatch("pane-created", 24), dispatch("assigned", 30), worker("blocked", "done", 100), completed(130), worker("running", "", 300), dispatch("pane-created", 400), dispatch("assigned", 406), worker("blocked", "done", 500), completed(499)}, 6, -1},
		"a dispatch before the run existed is dropped":            {[]object{dispatch("pane-created", -5), dispatch("assigned", 1), worker("blocked", "done", 100), completed(130)}, 6, -1},
	} {
		if startup, merge := runOverhead(created, c.log); startup != c.startup || merge != c.merge {
			t.Errorf("%s: startup=%v merge=%v, want %v and %v", name, startup, merge, c.startup, c.merge)
		}
	}
}

func TestMeasureOverhead(t *testing.T) {
	base := time.Now().Add(-5 * 24 * time.Hour).UTC()
	stamped := func(start time.Time, seconds int) string {
		return stamp(start.Add(time.Duration(seconds) * time.Second))
	}
	delegated := func(start time.Time, role string, assigned, done, completed int) []object {
		return []object{
			{"type": "run.created", "state": "queued", "actor": "hook", "at": stamped(start, 0)},
			{"type": "worker.dispatch", "actor": "hook", "worker": object{"dispatch_phase": "pane-created"}, "at": stamped(start, 10)},
			{"type": "worker.dispatch", "actor": "hook", "worker": object{"dispatch_phase": "assigned"}, "at": stamped(start, assigned)},
			{"type": "run.transition", "state": "blocked", "outcome": "done", "actor": "worker:" + role, "at": stamped(start, done)},
			{"type": "run.transition", "state": "completed", "actor": "coordinator", "at": stamped(start, completed)},
		}
	}
	created := object{"created_at": stamped(base, 0)}
	implementer := object{"worker": object{"role": "implementer"}}

	root := t.TempDir()
	for i, role := range []string{"implementer", "investigator", "planner", "integrator", "migrator"} {
		fakeRun(t, root, fmt.Sprintf("r%d", i), created, object{"worker": object{"role": role}}, delegated(base, role, 16+i, 100, 130+i))
	}
	fakeRun(t, root, "review", created, object{"worker": object{"role": "reviewer"}}, delegated(base, "reviewer", 900, 1000, 9000))
	fakeRun(t, root, "ci", created, object{"worker": object{"role": "ci-manager"}}, delegated(base, "ci-manager", 900, 1000, 9000))
	fakeRun(t, root, "parent", object{"created_at": stamped(base, 0), "mode": "coordination"}, implementer, delegated(base, "implementer", 900, 1000, 9000))
	fakeRun(t, root, "old", object{"created_at": stamp(base.Add(-60 * 24 * time.Hour))}, implementer, delegated(base, "implementer", 900, 1000, 9000))
	got := MeasureOverhead(root, time.Now().Add(-OverheadWindow))
	if got.Startup == nil || got.Merge == nil || *got.Startup != 8 || got.StartupSamples != 5 || *got.Merge != 42 || got.MergeSamples != 5 {
		t.Fatalf("only the five planned runs count: %s", shownOverhead(got))
	}

	ahead := t.TempDir()
	for i := 0; i < overheadMinSamples-1; i++ {
		fakeRun(t, ahead, fmt.Sprintf("r%d", i), created, implementer, delegated(base, "implementer", 16, 100, 130))
	}
	future := time.Now().Add(48 * time.Hour).UTC()
	fakeRun(t, ahead, "future", object{"created_at": stamped(future, 0)}, implementer, delegated(future, "implementer", 16, 100, 130))
	if got := MeasureOverhead(ahead, time.Now().Add(-OverheadWindow)); got.Startup != nil || got.Merge != nil || got.StartupSamples != overheadMinSamples-1 {
		t.Fatalf("a run dated in the future does not count: %s", shownOverhead(got))
	}

	reopened := t.TempDir()
	for i := 0; i < overheadMinSamples; i++ {
		log := delegated(base, "implementer", 16, 100, 130)
		if closed := map[int]int{0: 510, 1: 490}[i]; closed != 0 {
			log = append(log,
				object{"type": "run.transition", "state": "running", "actor": "worker:implementer", "at": stamped(base, 400)},
				object{"type": "run.transition", "state": "blocked", "outcome": "done", "actor": "worker:implementer", "at": stamped(base, 500)},
				object{"type": "run.transition", "state": "completed", "actor": "coordinator", "at": stamped(base, closed)})
		}
		fakeRun(t, reopened, fmt.Sprintf("r%d", i), created, implementer, log)
	}
	if got := MeasureOverhead(reopened, time.Now().Add(-OverheadWindow)); got.Startup == nil || got.StartupSamples != overheadMinSamples || got.Merge != nil || got.MergeSamples != overheadMinSamples-1 {
		t.Fatalf("a reopened run counts once, by its last report even when that is out of order: %s", shownOverhead(got))
	}

	slow := t.TempDir()
	for i := 0; i < overheadMinSamples; i++ {
		fakeRun(t, slow, fmt.Sprintf("r%d", i), created, implementer, delegated(base, "implementer", 90010, 100000, 200000))
	}
	if got := MeasureOverhead(slow, time.Now().Add(-OverheadWindow)); got.Startup == nil || *got.Startup != 90000 || got.Merge == nil || *got.Merge != 100010 {
		t.Fatalf("a median over a day is reported as measured: %s", shownOverhead(got))
	}
	if got := MeasureOverhead(filepath.Join(slow, "missing"), time.Time{}); got.Startup != nil || got.StartupSamples != 0 {
		t.Fatalf("a missing state root measures nothing: %s", shownOverhead(got))
	}
}
