package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"rkit/internal/core"
)

func newRun(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "ledger", "run")
	if ok, err := Init(dir, options{"--run-id": {"run"}}); !ok || err != nil {
		t.Fatal(err)
	}
	return dir
}

func checkpointOptions(t *testing.T, dir string, args ...string) options {
	t.Helper()
	spec, ok := Session.Child("checkpoint")
	if !ok {
		t.Fatal("checkpoint unavailable")
	}
	base := []string{dir, "--state", "running", "--actor", "coordinator", "--expected-revision", "0"}
	_, opts, err := parse(append(base, args...), spec, true)
	if err != nil {
		t.Fatal(err)
	}
	return opts
}

func checkpointedRun(t *testing.T) string {
	t.Helper()
	dir := newRun(t)
	opts := checkpointOptions(t, dir, "--summary", "Compare totals", "--increment-attempt",
		"--done", "Legacy total is 100", "--done", "Tax included",
		"--evidence", "old.csv", "--evidence", "password=HIDDEN",
		"--blocker", "missing export", "--decision-needed", "Confirm rounding")
	if _, err := Checkpoint(dir, opts); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCheckpointRejectsStaleRevision(t *testing.T) {
	dir := checkpointedRun(t)
	opts := checkpointOptions(t, dir, "--summary", "stale", "--done", "stale")
	read := func(name string) string {
		t.Helper()
		data, err := core.ReadText(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	before := map[string]string{}
	for _, file := range []string{"events.jsonl", "status.json", "progress.md"} {
		before[file] = read(file)
	}
	if _, err := Checkpoint(dir, opts); !errors.Is(err, ErrRevisionChanged) {
		t.Fatalf("expected stale write to fail: %v", err)
	}
	for file, previous := range before {
		if read(file) != previous {
			t.Errorf("rejected checkpoint changed %s", file)
		}
	}
}

func TestCheckpointSurvivesRoutineUpdates(t *testing.T) {
	dir := checkpointedRun(t)
	current, err := Status(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := Progress(dir, current); err != nil {
		t.Fatal("refresh failed", err)
	}
	if text, err := core.ReadText(filepath.Join(dir, "progress.md")); err != nil || !strings.Contains(text, "old.csv") || !strings.Contains(text, "Compare totals") {
		t.Fatal("refresh lost the current note", err)
	}
	if _, err := Update(dir, options{"--state": {"running"}, "--summary": {"Implementation started"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Checkpoint(dir, options{"--state": {"running"}, "--summary": {"More work"}}); err != nil {
		t.Fatal(err)
	}
	s, err := Status(dir)
	c := core.Obj(s["last_checkpoint"])
	if err != nil || s["summary"] != "More work" || rev(c) != 1 || attempt(c) != attempt(s) ||
		c["summary"] != "Compare totals" || c["decision_needed"] != "Confirm rounding" ||
		!reflect.DeepEqual(core.Array(c["done"]), []any{"Legacy total is 100", "Tax included"}) ||
		!reflect.DeepEqual(core.Array(c["blockers"]), []any{"missing export"}) ||
		!reflect.DeepEqual(core.Array(c["evidence"]), []any{"old.csv", "password=[REDACTED]"}) {
		t.Fatalf("bad checkpoint: %v (%v)", c, err)
	}
	for _, name := range []string{"progress.md", "status.json", "events.jsonl"} {
		text, err := core.ReadText(filepath.Join(dir, name))
		if err != nil || strings.Contains(text, "HIDDEN") ||
			(name == "progress.md" && (!strings.Contains(text, "old.csv") || !strings.Contains(text, "Legacy total is 100") || !strings.Contains(text, "More work"))) {
			t.Fatalf("wrong evidence in %s", name)
		}
	}
}

func TestNewCheckpointReplacesEvidenceAndArchivesByAttempt(t *testing.T) {
	dir := checkpointedRun(t)
	if _, err := Checkpoint(dir, options{"--state": {"running"}, "--done": {"new result"}}); err != nil {
		t.Fatal(err)
	}
	s, err := Status(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c := core.Obj(s["last_checkpoint"]); rev(c) != rev(s) || !reflect.DeepEqual(core.Array(c["done"]), []any{"new result"}) || len(core.Array(c["evidence"])) != 0 || core.Str(c["decision_needed"]) != "" {
		t.Fatal("combined old evidence with new claims", c)
	}
	if _, err := Update(dir, options{"--state": {"running"}, "--increment-attempt": {"true"}}); err != nil {
		t.Fatal(err)
	}
	s, err = Status(dir)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := core.ReadText(filepath.Join(dir, "attempts", "1", "progress.md"))
	if s["last_checkpoint"] != nil || err != nil || !strings.Contains(archive, "new result") {
		t.Fatal("did not isolate attempts", err)
	}
}

func TestCheckpointKeepsCurrentOutcomeSeparateFromEarlierEvidence(t *testing.T) {
	for _, state := range []string{"completed", "cancelled", "failed", "blocked"} {
		t.Run(state, func(t *testing.T) {
			dir := newRun(t)
			if _, err := Checkpoint(dir, options{"--state": {"running"}, "--summary": {"Compare invoices"},
				"--done": {"Checked companies"}, "--evidence": {"old.csv"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := Checkpoint(dir, options{"--state": {state}, "--summary": {"Current outcome"}}); err != nil {
				t.Fatal(err)
			}
			text, err := core.ReadText(filepath.Join(dir, "progress.md"))
			current, previous, ok := strings.Cut(text, "## Previous checkpoint")
			if err != nil || !ok || !strings.Contains(current, "Current outcome") ||
				strings.Contains(current, "old.csv") || !strings.Contains(previous, "old.csv") {
				t.Fatalf("missing outcome or misplaced evidence: %v\n%s", err, text)
			}
			if (state == "failed" || state == "blocked") && !strings.Contains(current, "## Blockers\n\n- Current outcome") {
				t.Fatal("missing reason", current)
			}
		})
	}
}

func TestInboxFollowsCurrentCoordinator(t *testing.T) {
	t.Setenv("RKIT_RUN_DIR", "")
	r := object{"coordinator": object{"session_id": "creator", "pane_id": "first"}}
	w := object{"coordinator_session": "dispatcher", "coordinator_pane": "second"}
	s := object{"worker": w}
	check := func(owner, pane, want string) {
		t.Helper()
		c := caller{side: "coordinator", owner: owner, pane: pane}
		got, err := c.authorize("", r, s)
		if got != want || (err == nil) != (want != "") {
			t.Fatalf("owner=%s pane=%s: got %q, %v; want %q", owner, pane, got, err, want)
		}
	}
	check("dispatcher", "second", "dispatcher")
	check("dispatcher", "third", "dispatcher")
	check("creator", "second", "")
	check("other", "second", "")
	r["trigger"] = object{"session_origin": true}
	check("dispatcher", "second", "")
	check("creator", "third", "creator")
	delete(r, "trigger")
	delete(w, "coordinator_session")
	check("creator", "third", "creator")
	delete(core.Obj(r["coordinator"]), "session_id")
	check("creator", "third", "")
	check("creator", "second", "second")
}

func TestConcurrentRevisionAndInbox(t *testing.T) {
	dir := newRun(t)
	var wg sync.WaitGroup
	const n = 12
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := change("update", dir, options{"--state": {"running"}, "--actor": {"hook"}, "--expected-revision": {"0"}, "--worker-json": {`{"assignment_id":"a"}`}})
			if err != nil && !errors.Is(err, ErrRevisionChanged) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	log := events(dir)
	if len(log) != 2 || rev(log[1]) != 1 {
		t.Fatalf("non-atomic update: %v", log)
	}
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, _, err := inboxLocked(dir, "", "send", caller{side: "coordinator"}, options{"--key": {fmt.Sprint(i % 5)}, "--kind": {"note"}, "--body": {"body"}})
			if err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	s, err := Status(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(core.Array(s["inbox_messages"])) != 5 || rev(s) != 1 {
		t.Fatalf("messages lost or repeated: %v", s)
	}
}

func TestAssessmentOwnershipAndRevision(t *testing.T) {
	t.Setenv("RKIT_CALLER_SESSION", "another")
	if _, set := os.LookupEnv("RKIT_RUN_DIR"); set {
		t.Setenv("RKIT_RUN_DIR", "")
		os.Unsetenv("RKIT_RUN_DIR")
	}
	dir := filepath.Join(t.TempDir(), "ledger", "goal")
	subject := object{"repository": "a/b", "head": strings.Repeat("a", 40), "base": strings.Repeat("b", 40), "policy": "p"}
	plan := object{"subject": subject, "goals": []string{"local"}}
	trigger, _ := core.EncodeJSON(object{"assessment": plan}, false)
	if _, err := Init(dir, options{"--run-id": {"goal"}, "--trigger-json": {string(trigger)}, "--session-id": {"owner"}}); err != nil {
		t.Fatal(err)
	}
	evidence := filepath.Join(dir, "observations.json")
	obs := object{"check": "reproduction", "source": "test", "verdict": "fix", "at": "2026-01-01T00:00:00Z", "id": "bug"}
	if err := core.AtomicJSON(evidence, []object{{"subject": subject, "observations": []object{obs}}}); err != nil {
		t.Fatal(err)
	}
	o := options{"--run-dir": {dir}, "--expected-revision": {"0"}, "--evidence": {evidence}}
	if _, _, e := assess(o); e == nil {
		t.Fatal("accepted a different session")
	}
	t.Setenv("RKIT_CALLER_SESSION", "owner")
	o["--expected-revision"] = []string{"1"}
	if _, _, e := assess(o); e == nil {
		t.Fatal("accepted stale revision")
	}
	path := filepath.Join(dir, "assessment.json")
	if core.IsFile(path) {
		t.Fatal("failed assessment persisted")
	}
	o["--expected-revision"] = []string{"0"}
	for range 2 {
		if _, code, e := assess(o); e != nil || code != 12 {
			t.Fatalf("%d %v", code, e)
		}
	}
	prior, err := core.Object(path)
	if err != nil || len(core.Array(prior["batches"])) != 1 {
		t.Fatalf("receipt: %v %v", prior, err)
	}
	if _, code, e := assess(options{"--run-dir": {dir}}); e != nil || code != 12 {
		t.Fatalf("read back: %d %v", code, e)
	}
}

func TestRedactionBeforePersistingSummary(t *testing.T) {
	dir := newRun(t)
	_, err := change("update", dir, options{"--state": {"running"}, "--actor": {"coordinator"}, "--summary": {"password　= DEMO_A Bearer\u00a0DEMO_B Authorization　: Basic DEMO_C"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"status.json", "events.jsonl"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "DEMO_") {
			t.Errorf("%s retained the unmasked value", name)
		}
	}
}

func TestRejectedChangesLeaveNoTrace(t *testing.T) {
	for _, state := range []string{"running", "completed", "failed", "cancelled"} {
		t.Run(state, func(t *testing.T) {
			dir := newRun(t)
			if _, err := change("update", dir, options{"--state": {state}, "--actor": {"hook"}, "--worker-json": {`{"assignment_id":"original"}`}}); err != nil {
				t.Fatal(err)
			}
			before, err := Status(dir)
			if err != nil {
				t.Fatal(err)
			}
			log := events(dir)
			reject := func(cmd string, o options) {
				t.Helper()
				if _, err := change(cmd, dir, o); err == nil {
					t.Fatalf("accepted %s %v", cmd, o)
				}
				after, err := Status(dir)
				if err != nil || !reflect.DeepEqual(before, after) || !reflect.DeepEqual(log, events(dir)) {
					t.Fatalf("%s changed status or events after refusal: %v", cmd, err)
				}
			}
			reject("update", options{"--state": {state}, "--actor": {"hook"}, "--expected-revision": {"0"}})
			worker := options{"--worker-json": {`{"assignment_id":"new"}`}}
			if state == "running" {
				reject("set-worker", worker)
				worker["--replace"] = []string{"true"}
				if _, err := change("set-worker", dir, worker); err != nil {
					t.Fatal(err)
				}
				return
			}
			reject("update", options{"--state": {"running"}, "--actor": {"hook"}})
			worker["--replace"] = []string{"true"}
			reject("set-worker", worker)
		})
	}
}

func TestOlderCheckCannotOverwriteNewerFailure(t *testing.T) {
	dir := newRun(t)
	r, err := Spec(dir)
	if err != nil {
		t.Fatal(err)
	}
	start := func() object {
		t.Helper()
		result, err := recordCheck(dir, r, "test", object{"state": "running", "fingerprint": "snapshot"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	first, second := start(), start()
	finish := func(record object, state string, code int) error {
		record["state"], record["exit_code"] = state, code
		_, err := recordCheck(dir, r, "test", record, core.Int(record["started_revision"], -1))
		return err
	}
	if err := finish(second, "failed", 1); err != nil {
		t.Fatal(err)
	}
	if err := finish(first, "passed", 0); !errors.Is(err, ErrRevisionChanged) {
		t.Fatalf("late completion: %v", err)
	}
	s, err := Status(dir)
	if err != nil || core.Obj(core.Obj(s["verification"])["test"])["state"] != "failed" {
		t.Fatalf("%v %v", s, err)
	}
}

func TestFollowupChecksChildIdentity(t *testing.T) {
	dir := t.TempDir()
	record := object{"run_id": "child"}
	status := object{"state": "completed", "worker": object{"external": true}}
	record["trigger"] = object{"external": true, "type": "local.review"}
	for _, tc := range []struct {
		child any
		ok    bool
	}{
		{nil, true},
		{object{"run_dir": core.RealPath(dir)}, true},
		{object{"run_dir": "/elsewhere"}, false},
		{"damaged", false},
	} {
		parent := object{"children": object{"child": tc.child}}
		if err := followable(dir, record, status, parent, nil, true); (err == nil) != tc.ok {
			t.Errorf("child %v: %v", tc.child, err)
		}
	}
}
