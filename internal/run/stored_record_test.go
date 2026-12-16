package run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"testing"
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
