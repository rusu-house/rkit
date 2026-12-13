package run

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The Rust executable is an optional differential oracle. Every test uses an
// isolated HOME and no installed CLI, browser, credential store or Herdr session.
func rust(t *testing.T, home string, code int, args ...string) map[string]any {
	t.Helper()
	binary := os.Getenv("AI_HARNESS_REFERENCE")
	if binary == "" {
		t.Skip("make parity enables comparison with the reference CLI")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("AI_HARNESS_REFERENCE must be absolute")
	}
	c := exec.Command(binary, args...)
	c.Dir = home
	c.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	data, err := c.CombinedOutput()
	if c.ProcessState == nil || c.ProcessState.ExitCode() != code {
		t.Fatalf("%v: %s %v", args, data, err)
	}
	var record map[string]any
	if code == 0 && json.Unmarshal(data, &record) != nil {
		t.Fatalf("expected JSON, got %s", data)
	}
	return record
}
func fixture(dir string) []string {
	return []string{"run-state", "init", dir, "--run-id", filepath.Base(dir), "--kind", "test", "--objective", "verify", "--cwd", "/tmp"}
}
func start(dir string) []string {
	return []string{"run-state", "update", dir, "--state", "running", "--actor", "hook", "--summary", "started", "--expected-revision", "0", "--increment-attempt", "--worker-json", `{"name":"w","assignment_id":"a"}`}
}
func TestRustFixture(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "runs", "repo", "r")
	rust(t, home, 0, fixture(dir)...)
	rust(t, home, 3, fixture(dir)...)
	s := rust(t, home, 0, start(dir)...)
	if s["revision"] != float64(1) || s["schema_version"] != float64(2) {
		t.Fatalf("%v", s)
	}
	rust(t, home, 1, start(dir)...)
	send := []string{"run-inbox", dir, "send", "--kind", "note", "--key", "k", "--body", "body"}
	m := rust(t, home, 0, send...)
	if again := rust(t, home, 0, send...); again["id"] != m["id"] {
		t.Fatal("duplicate message")
	}
}

// A suspended run is resumed by Go and then by Rust without a migration.
func TestInteroperability(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "runs", "repo", "one")
	rust(t, home, 0, fixture(dir)...)
	if code := Run("run-state", start(dir)[1:]); code != 0 {
		t.Fatalf("start: %d", code)
	}
	m, err := executeInbox(dir, "send", caller{side: "coordinator"}, options{"--key": {"first"}, "--body": {"test"}, "--kind": {"request"}})
	if err != nil {
		t.Fatal(err)
	}
	repeated := rust(t, home, 0, "run-inbox", dir, "send", "--kind", "request", "--key", "first", "--body", "test")
	if repeated["id"] != object(m)["id"] {
		t.Fatal("Rust did not recognize Go message")
	}
	next := rust(t, home, 0, "run-state", "update", dir, "--state", "completed", "--summary", "accepted", "--actor", "coordinator", "--expected-revision", "1")
	if next["revision"] != float64(2) {
		t.Fatalf("unexpected Rust revision %v", next)
	}
	if code := Run("run-state", fixture(dir)[1:]); code != 3 {
		t.Fatalf("restart: %d", code)
	}
	other := filepath.Join(home, "runs", "repo", "two")
	if code := Run("run-state", fixture(other)[1:]); code != 0 {
		t.Fatalf("init: %d", code)
	}
	rust(t, home, 0, start(other)...)
	if _, err := change("update", other, options{"--state": {"completed"}, "--expected-revision": {"1"}, "--actor": {"hook"}}); err != nil {
		t.Fatal(err)
	}
}

// Use the v2 wire format directly so reader and writer changes cannot mask
// one another when the Rust executable is unavailable.
func TestResumeV2Record(t *testing.T) {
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
	s, err := status(dir)
	if err != nil || s["state"] != "completed" || rev(s) != 2 || s["schema_version"] != json.Number("2") ||
		object(s["worker"])["assignment_id"] != "a" || object(s["extension"])["opaque_id"] != json.Number("9007199254740993") {
		t.Fatalf("lost v2 data: %v %v", s, err)
	}
}
