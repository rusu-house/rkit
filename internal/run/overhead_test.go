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

func fakeRun(t *testing.T, root, name string, run, status obj, log []obj) {
	t.Helper()
	dir := filepath.Join(root, "runs", "ledger", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for file, record := range map[string]obj{"run.json": run, "status.json": status} {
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

func TestRunOverhead(t *testing.T) {
	created := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Second)
	at := func(seconds int) string { return stamp(created.Add(time.Duration(seconds) * time.Second)) }
	dispatch := func(phase string, seconds int) obj {
		return obj{"type": "worker.dispatch", "actor": "hook", "worker": obj{"dispatch_phase": phase}, "at": at(seconds)}
	}
	worker := func(state, outcome string, seconds int) obj {
		return obj{"type": "run.transition", "state": state, "outcome": outcome, "actor": "worker:implementer", "at": at(seconds)}
	}
	completed := func(seconds int) obj {
		return obj{"type": "run.transition", "state": "completed", "actor": "coordinator", "at": at(seconds)}
	}
	for name, c := range map[string]struct {
		log            []obj
		startup, merge float64
	}{
		"the first assignment ends startup":         {[]obj{dispatch("pane-created", 5), dispatch("started", 7), dispatch("assigned", 17), dispatch("assigned", 390)}, 17, -1},
		"integration starts at the last report":     {[]obj{dispatch("assigned", 17), worker("blocked", "done", 100), worker("running", "", 400), worker("blocked", "done", 500), completed(533)}, 17, 33},
		"an unfinished report stops the clock":      {[]obj{dispatch("assigned", 17), worker("blocked", "done", 100), worker("blocked", "partial", 150), completed(4000)}, 17, -1},
		"a reopened run keeps its last integration": {[]obj{dispatch("assigned", 17), worker("blocked", "done", 100), completed(130), worker("running", "", 400), worker("blocked", "done", 500), completed(533)}, 17, 33},
		"a run never assigned has no startup":       {[]obj{dispatch("pane-created", 5), worker("blocked", "done", 100), completed(130)}, -1, 30},
	} {
		if startup, merge := runOverhead(created, c.log); startup != c.startup || merge != c.merge {
			t.Errorf("%s: startup=%v merge=%v, want %v and %v", name, startup, merge, c.startup, c.merge)
		}
	}
}

func TestMeasureOverhead(t *testing.T) {
	root, base := t.TempDir(), time.Now().Add(-5*24*time.Hour).UTC()
	at := func(seconds int) string { return stamp(base.Add(time.Duration(seconds) * time.Second)) }
	delegated := func(role string, assigned, done, completed int) []obj {
		return []obj{
			{"type": "run.created", "state": "queued", "actor": "hook", "at": at(0)},
			{"type": "worker.dispatch", "actor": "hook", "worker": obj{"dispatch_phase": "assigned"}, "at": at(assigned)},
			{"type": "run.transition", "state": "blocked", "outcome": "done", "actor": "worker:" + role, "at": at(done)},
			{"type": "run.transition", "state": "completed", "actor": "coordinator", "at": at(completed)},
		}
	}
	created := obj{"created_at": at(0)}
	for i, role := range []string{"implementer", "investigator", "planner", "integrator", "migrator"} {
		fakeRun(t, root, fmt.Sprintf("r%d", i), created, obj{"worker": obj{"role": role}}, delegated(role, 15+i, 100, 130+i))
	}
	fakeRun(t, root, "review", created, obj{"worker": obj{"role": "reviewer"}}, delegated("reviewer", 900, 1000, 9000))
	fakeRun(t, root, "ci", created, obj{"worker": obj{"role": "ci-manager"}}, delegated("ci-manager", 900, 1000, 9000))
	fakeRun(t, root, "parent", obj{"created_at": at(0), "mode": "coordination"}, obj{"worker": obj{"role": "implementer"}}, delegated("implementer", 900, 1000, 9000))
	fakeRun(t, root, "old", obj{"created_at": stamp(base.Add(-60 * 24 * time.Hour))}, obj{"worker": obj{"role": "implementer"}}, delegated("implementer", 900, 1000, 9000))
	got := MeasureOverhead(root, time.Now().Add(-OverheadWindow))
	if got.Startup == nil || got.Merge == nil || *got.Startup != 17 || got.StartupSamples != 5 || *got.Merge != 32 || got.MergeSamples != 5 {
		t.Fatalf("only the five planned runs count: %+v", got)
	}

	reopened := t.TempDir()
	for i := 0; i < overheadMinSamples-1; i++ {
		log := delegated("implementer", 15, 100, 130)
		if i == 0 {
			log = append(log,
				obj{"type": "run.transition", "state": "running", "actor": "worker:implementer", "at": at(400)},
				obj{"type": "run.transition", "state": "blocked", "outcome": "done", "actor": "worker:implementer", "at": at(500)},
				obj{"type": "run.transition", "state": "completed", "actor": "coordinator", "at": at(510)})
		}
		fakeRun(t, reopened, fmt.Sprintf("r%d", i), created, obj{"worker": obj{"role": "implementer"}}, log)
	}
	if got := MeasureOverhead(reopened, time.Now().Add(-OverheadWindow)); got.Startup != nil || got.Merge != nil || got.StartupSamples != overheadMinSamples-1 || got.MergeSamples != overheadMinSamples-1 {
		t.Fatalf("fewer than %d runs stay unknown, even when one completed twice: %+v", overheadMinSamples, got)
	}

	slow := t.TempDir()
	for i := 0; i < overheadMinSamples; i++ {
		fakeRun(t, slow, fmt.Sprintf("r%d", i), created, obj{"worker": obj{"role": "implementer"}}, delegated("implementer", 90000, 100000, 200000))
	}
	if got := MeasureOverhead(slow, time.Now().Add(-OverheadWindow)); got.Startup == nil || *got.Startup != 90000 || got.Merge == nil || *got.Merge != 100000 {
		t.Fatalf("a median over a day is reported as measured: %+v", got)
	}
	if got := MeasureOverhead(filepath.Join(slow, "missing"), time.Time{}); got.Startup != nil || got.StartupSamples != 0 {
		t.Fatalf("a missing state root measures nothing: %+v", got)
	}
}
