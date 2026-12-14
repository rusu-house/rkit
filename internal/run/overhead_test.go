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

func TestMeasureOverhead(t *testing.T) {
	root, base := t.TempDir(), time.Now().Add(-48*time.Hour).UTC()
	at := func(seconds int) string { return stamp(base.Add(time.Duration(seconds) * time.Second)) }
	delegated := func(role string, bound, done, completed int) []obj {
		return []obj{
			{"type": "run.created", "state": "queued", "actor": "hook", "at": at(0)},
			{"type": "worker.dispatch", "actor": "hook", "worker": obj{"dispatch_phase": "pane-created"}, "at": at(5)},
			{"type": "worker.dispatch", "actor": "hook", "worker": obj{"dispatch_phase": "started"}, "at": at(7)},
			{"type": "worker.session_bound", "actor": "worker:" + role, "at": at(5 + bound)},
			{"type": "worker.dispatch", "actor": "hook", "worker": obj{"dispatch_phase": "assigned"}, "at": at(5 + bound)},
			{"type": "run.transition", "state": "running", "actor": "worker:" + role, "at": at(5 + bound)},
			{"type": "run.transition", "state": "blocked", "outcome": "done", "actor": "worker:" + role, "at": at(done)},
			{"type": "run.transition", "state": "completed", "actor": "coordinator", "at": at(completed)},
		}
	}
	created := obj{"created_at": at(0)}
	for i, role := range []string{"implementer", "investigator", "planner", "integrator", "migrator"} {
		fakeRun(t, root, fmt.Sprintf("r%d", i), created, obj{"worker": obj{"role": role}}, delegated(role, 10+i, 100, 130+i))
	}
	fakeRun(t, root, "review", created, obj{"worker": obj{"role": "reviewer"}}, delegated("reviewer", 900, 1000, 9000))
	fakeRun(t, root, "ci", created, obj{"worker": obj{"role": "ci-manager"}}, delegated("ci-manager", 900, 1000, 9000))
	fakeRun(t, root, "parent", obj{"created_at": at(0), "mode": "coordination"}, obj{"worker": obj{"role": "implementer"}}, delegated("implementer", 900, 1000, 9000))
	fakeRun(t, root, "old", obj{"created_at": stamp(base.Add(-60 * 24 * time.Hour))}, obj{"worker": obj{"role": "implementer"}}, delegated("implementer", 900, 1000, 9000))
	followup := append(delegated("implementer", 12, 100, 0)[:7],
		obj{"type": "worker.dispatch", "actor": "hook", "worker": obj{"dispatch_phase": "assigned"}, "at": at(390)},
		obj{"type": "run.transition", "state": "running", "actor": "worker:implementer", "at": at(400)},
		obj{"type": "run.transition", "state": "blocked", "outcome": "done", "actor": "worker:implementer", "at": at(500)},
		obj{"type": "run.transition", "state": "completed", "actor": "coordinator", "at": at(533)})
	fakeRun(t, root, "followup", created, obj{"worker": obj{"role": "implementer"}}, followup)
	partial := delegated("investigator", 11, 100, 4000)
	partial[6]["outcome"] = "partial"
	fakeRun(t, root, "partial", created, obj{"worker": obj{"role": "investigator"}}, partial)

	got := MeasureOverhead(root, time.Now().Add(-OverheadWindow))
	if got.Startup == nil || got.Merge == nil {
		t.Fatalf("expected both medians, got %+v", got)
	}
	if *got.Startup != 17 || got.StartupSamples != 7 || *got.Merge != 33 || got.MergeSamples != 6 {
		t.Fatalf("startup=%d (%d runs) merge=%d (%d runs)", *got.Startup, got.StartupSamples, *got.Merge, got.MergeSamples)
	}

	few := t.TempDir()
	for i := 0; i < overheadMinSamples-1; i++ {
		fakeRun(t, few, fmt.Sprintf("r%d", i), created, obj{"worker": obj{"role": "implementer"}}, delegated("implementer", 10, 100, 130))
	}
	if got := MeasureOverhead(few, time.Now().Add(-OverheadWindow)); got.Startup != nil || got.Merge != nil || got.StartupSamples != overheadMinSamples-1 {
		t.Fatalf("a median of fewer than %d runs must stay unknown: %+v", overheadMinSamples, got)
	}
	if got := MeasureOverhead(filepath.Join(few, "missing"), time.Time{}); got.Startup != nil || got.StartupSamples != 0 {
		t.Fatalf("a missing state root measures nothing: %+v", got)
	}
}
