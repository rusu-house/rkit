package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"rkit/internal/testkit"
	"strings"
	"testing"
)

func TestTaskProof(t *testing.T) {
	t.Parallel()
	root := repo(t)
	testkit.Setenv(t, "RKIT_STATE_DIR", t.TempDir())
	testkit.Setenv(t, "RKIT_ROLE", "")
	testkit.Setenv(t, "RKIT_RUN_DIR", "")
	counter := filepath.Join(t.TempDir(), "counter")
	testkit.Setenv(t, "COUNTER", counter)
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("probe", "#!/bin/sh\necho attempt >> \"$COUNTER\"\ntest -f repaired\n")
	write("behavior", "sensitive-example")
	call := func(code int, args ...string) string {
		t.Helper()
		got := invoke(t, root, rkitBinary, "", append([]string{"session"}, args...)...)
		if got.code != code {
			t.Fatalf("%v: wanted %d, got %+v", args, code, got)
		}
		return strings.TrimSpace(got.stdout)
	}
	dir := call(0, "new", "repair", "--regression", "./probe", "--equivalent", "cat behavior", "--prove", "test -f repaired")
	call(1, "verify", dir, "--", "./probe")
	call(1, "baseline", dir, "--", "test", "-f", "repaired")
	call(0, "baseline", dir, "--", "./probe")
	call(0, "baseline", dir, "--", "cat", "behavior")
	call(1, "verify", dir, "--", "cat", "behavior")
	call(1, "metrics", dir, "--outcome", "correct")
	write("repaired", "fixed")
	call(1, "baseline", dir, "--", "./probe")
	write("behavior", "oops")
	call(1, "verify", dir, "--", "cat", "behavior")
	call(1, "done", dir, "incorrect")
	write("behavior", "sensitive-example")
	call(1, "continue", dir, "--check", "./probe", "--check", "touch undeclared")
	if _, err := os.Stat(filepath.Join(root, "undeclared")); !os.IsNotExist(err) {
		t.Fatal("unapproved command ran")
	}
	call(10, "continue", dir, "--check", "./probe")
	call(0, "continue", dir, "--check", "./probe", "--check", "cat behavior", "--check", "test -f repaired")
	if b, err := os.ReadFile(counter); err != nil || string(b) != "attempt\nattempt\n" {
		t.Fatal("repeated completed work", string(b), err)
	}
	if text := call(0, "verify", dir); strings.Contains(text, "sensitive-example") {
		t.Fatal("leaked probe output")
	}
	brief := call(0, "brief", dir, "--current")
	if !strings.Contains(brief, `"task":`+call(0, "brief", dir)) || !strings.Contains(brief, `"ready":true`) ||
		strings.Contains(brief, "sensitive-example") || strings.Contains(brief, "fingerprint") {
		t.Fatal(brief)
	}
	write("new-change", "invalidate")
	call(1, "done", dir, "stale")
	call(0, "continue", dir, "--check", "./probe", "--check", "cat behavior", "--check", "test -f repaired")
	call(0, "done", dir, "verified")
	call(2, "audit", dir, "--", "./probe")
	call(2, "audit", dir, "--", filepath.Join(root, "probe"))
	call(2, "audit", dir, "--", "not-a-grader")
	call(1, "audit", dir, "--", "test", "-f", "not-present")
	if !strings.Contains(call(0, "metrics", dir), "incorrect") {
		t.Fatal("missing independent outcome")
	}
	call(0, "audit", dir, "--", "grep", "fixed", "repaired")
	write("repaired", "changed")
	call(2, "audit", dir, "--", "true")
	call(1, "metrics", dir, "--cost-usd", "NaN")
	call(1, "metrics", dir, "--interventions", "-1")
	call(0, "metrics", dir, "--outcome", "correct", "--interventions", "0", "--cost-usd", "0.75")
	var m map[string]any
	if err := json.Unmarshal([]byte(call(0, "metrics", dir)), &m); err != nil || m["outcome"] != "correct" || m["first_pass"] != false || m["recovered"] != true || m["task_checks_passed"] != true || m["tokens"] != nil {
		t.Fatal(m, err)
	}
	if text := call(0, "stats"); !strings.Contains(text, "\"usd_per_success\": 0.75") {
		t.Fatal(text)
	}
}

func TestContinueAfterFailure(t *testing.T) {
	t.Parallel()
	root := repo(t)
	state := t.TempDir()
	testkit.Setenv(t, "RKIT_STATE_DIR", state)
	counter := filepath.Join(state, "calls")
	testkit.Setenv(t, "COUNTER", counter)
	testkit.Setenv(t, "RESULT", "7")
	testkit.Command(t, filepath.Join(root, "check"), "#!/bin/sh\necho \"$1\" >> \"$COUNTER\"\nif test \"$1\" = second; then exit \"$RESULT\"; fi\n")
	checks := []string{"--check", "./check first", "--check", "./check second", "--check", "./check last"}
	created := invoke(t, root, rkitBinary, "", append([]string{"session", "new", "resume"}, checks...)...)
	if created.code != 0 {
		t.Fatal(created)
	}
	dir := strings.TrimSpace(created.stdout)
	resume := func(code int, message string, args ...string) {
		t.Helper()
		got := invoke(t, root, rkitBinary, "", append([]string{"session", "continue", dir}, args...)...)
		if got.code != code || !strings.Contains(got.stderr, message) {
			t.Fatalf("want %d and %q, got %+v", code, message, got)
		}
	}
	resume(7, "exit 7): ./check second", checks...)
	testkit.Setenv(t, "RESULT", "0")
	resume(10, "./check last", checks[:4]...)
	resume(0, "Skipped 2", checks...)
	resume(0, "Skipped 3", checks...)
	if err := os.WriteFile(filepath.Join(root, "edit"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	resume(0, "", checks...)
	if got, err := os.ReadFile(counter); err != nil || string(got) != "first\nsecond\nsecond\nlast\nfirst\nsecond\nlast\n" {
		t.Fatalf("unexpected run order: %s (%v)", got, err)
	}
}

func TestRejectInvalidBaseline(t *testing.T) {
	t.Parallel()
	root := repo(t)
	testkit.Setenv(t, "RKIT_STATE_DIR", t.TempDir())
	for _, pair := range [][2]string{{"--regression", "true"}, {"--regression", "no-such-program-rkit"}, {"--equivalent", "true"}, {"--equivalent", "false"}} {
		got := invoke(t, root, rkitBinary, "", "session", "new", "repro", pair[0], pair[1])
		if got.code != 0 {
			t.Fatal(got)
		}
		if b := invoke(t, root, rkitBinary, "", "session", "baseline", strings.TrimSpace(got.stdout), "--", pair[1]); b.code == 0 {
			t.Fatal(pair)
		}
	}
}

func TestAuditChangedPath(t *testing.T) {
	t.Parallel()
	root := repo(t)
	testkit.Setenv(t, "RKIT_STATE_DIR", t.TempDir())
	testkit.Setenv(t, "RKIT_ROLE", "")
	testkit.Setenv(t, "RKIT_RUN_DIR", "")
	bin := t.TempDir()
	probe := filepath.Join(bin, "check-fix")
	testkit.Command(t, probe, "#!/bin/sh\nexit 0\n")
	original := os.Getenv("PATH")
	testkit.Setenv(t, "PATH", bin+":"+original)
	call := func(code int, args ...string) string {
		t.Helper()
		got := invoke(t, root, rkitBinary, "", append([]string{"session"}, args...)...)
		if got.code != code {
			t.Fatalf("%v: wanted %d, got %+v", args, code, got)
		}
		return strings.TrimSpace(got.stdout)
	}
	dir := call(0, "new", "Verify 0123456789012345678901234567890123456789", "--prove", "check-fix")
	call(0, "verify", dir, "--", "check-fix")
	call(0, "done", dir, "checked")
	testkit.Setenv(t, "PATH", original)
	call(2, "audit", dir, "--", probe)
	call(0, "audit", dir, "--", "true")
}
