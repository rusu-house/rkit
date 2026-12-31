package run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"rkit/internal/core"
)

// Use the stored format directly so reader and writer changes cannot mask
// one another.
func TestResumeStoredRecord(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ledger", "one")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for file, body := range map[string]string{
		"run.json": `{"schema_version":2,"run_id":"one","mode":"execution","kind":"test","cwd":"/tmp","retry_policy":{"max_attempts":3}}`,
		"status.json": `{"schema_version":2,"run_id":"one","state":"running","revision":1,"attempt":1,
  "worker":{"name":"w","assignment_id":"a"},"extension":{"opaque_id":9007199254740993}}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := change("update", dir, options{"--expected-revision": {"1"}, "--actor": {"hook"}, "--state": {"completed"}}); err != nil {
		t.Fatal(err)
	}
	s, err := Status(dir)
	if err != nil || s["state"] != "completed" || rev(s) != 2 || s["schema_version"] != json.Number("2") ||
		core.Obj(s["worker"])["assignment_id"] != "a" || core.Obj(s["extension"])["opaque_id"] != json.Number("9007199254740993") {
		t.Fatalf("lost stored data: %v %v", s, err)
	}
}

func TestInitRetriesOnlyBeforeProgress(t *testing.T) {
	for _, tc := range []struct {
		name, events string
		recover      bool
	}{
		{"empty events", "", true},
		{"existing event", "{\"type\":\"run.updated\"}\n", false},
		{"truncated event", "{", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := newRun(t)
			progress := filepath.Join(dir, "progress.md")
			log := filepath.Join(dir, "events.jsonl")
			if err := os.Remove(progress); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(log, []byte(tc.events), 0600); err != nil {
				t.Fatal(err)
			}
			created, err := Init(dir, options{"--run-id": {"run"}})
			if created != tc.recover || (err == nil) != tc.recover {
				t.Fatalf("created = %t, err = %v", created, err)
			}
			if tc.recover {
				if entries := events(dir); !core.IsFile(progress) || len(entries) != 1 || entries[0]["type"] != "run.created" {
					t.Fatalf("incomplete recovery: %v", entries)
				}
				return
			}
			if data, err := os.ReadFile(log); err != nil || string(data) != tc.events || core.IsFile(progress) {
				t.Fatalf("evidence of prior work changed: %q, %v", data, err)
			}
		})
	}
}

func TestReopenPreservesAssignmentDuringDispatch(t *testing.T) {
	dir := newRun(t)
	if _, err := Update(dir, options{"--state": {"blocked"}, "--worker-json": {`{"assignment_id":"original"}`}}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(filepath.Dir(filepath.Dir(dir)), ".panes.lock"), filepath.Join(dir, ".dispatch.lock")} {
		guard, err := core.Lock(path, false)
		if err != nil {
			t.Fatal(err)
		}
		_, err = Reopen(dir, nil)
		guard.Close()
		if err == nil {
			t.Fatalf("reopened while %s held", path)
		}
		s, err := Status(dir)
		if err != nil || s["state"] != "blocked" || core.Obj(s["worker"])["assignment_id"] != "original" || rev(s) != 1 {
			t.Fatalf("assignment changed: %v, %v", s, err)
		}
	}
	if s, err := Reopen(dir, nil); err != nil || s["state"] != "queued" || rev(s) != 2 {
		t.Fatalf("retry after dispatch: %v, %v", s, err)
	}
}

func TestStatusReadErrorReleasesLock(t *testing.T) {
	dir := newRun(t)
	if err := os.WriteFile(filepath.Join(dir, "status.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStatus(dir); err == nil {
		t.Fatal("read a truncated status")
	}
	// A repair must be able to take the lock immediately.
	guard, err := core.Lock(filepath.Join(dir, ".state.lock"), false)
	if err != nil {
		t.Fatalf("status lock leaked after read failure: %v", err)
	}
	guard.Close()
}
