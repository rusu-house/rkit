package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func stopVerifyRepo(t *testing.T, policy string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("RKIT_CONFIG", "")
	t.Setenv("RKIT_STATE_DIR", home)
	t.Setenv("RKIT_STOP_VERIFY", "on")
	t.Setenv("HERDR_ENV", "")
	root := t.TempDir()
	src, work := filepath.Join(root, "src"), filepath.Join(root, "work")
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.MkdirAll(filepath.Join(src, ".rkit"), 0o755); err != nil {
		t.Fatal(err)
	}
	git(src, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(src, ".rkit/verification.json"), []byte(policy), 0o644); err != nil {
		t.Fatal(err)
	}
	git(src, "add", ".rkit/verification.json")
	git(src, "commit", "-q", "-m", "policy")
	git(root, "clone", "-q", src, work)
	if err := os.WriteFile(filepath.Join(work, "change.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return work
}

func TestStopVerifyBlocksUntilChecksPass(t *testing.T) {
	work := stopVerifyRepo(t, `{"mode":"enforce","checks":["test -f ok.txt"],"inputs":[]}`)
	event := func(session string) obj { return obj{"cwd": work, "session_id": session} }
	for i := range stopVerifyRounds {
		if stopVerify(event("one")) != 2 {
			t.Fatalf("round %d did not block a failing check", i+1)
		}
	}
	if stopVerify(event("one")) != 0 {
		t.Fatal("kept blocking after the round limit")
	}
	if stopVerify(event("two")) != 2 {
		t.Fatal("another session inherited the release")
	}
	if err := os.WriteFile(filepath.Join(work, "ok.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if stopVerify(event("two")) != 0 {
		t.Fatal("blocked a passing check")
	}
	if err := os.Remove(filepath.Join(work, "ok.txt")); err != nil {
		t.Fatal(err)
	}
	if stopVerify(event("two")) != 2 {
		t.Fatal("reused a pass after the worktree changed")
	}
}

func TestStopVerifyShadowAndQuietCases(t *testing.T) {
	work := stopVerifyRepo(t, `{"mode":"enforce","checks":["false"],"inputs":[]}`)
	t.Setenv("RKIT_STOP_VERIFY", "shadow")
	if stopVerify(obj{"cwd": work, "session_id": "s"}) != 0 {
		t.Fatal("shadow blocked")
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv("RKIT_STATE_DIR"), "events.jsonl"))
	if err != nil || !strings.Contains(string(data), "stop-verify") {
		t.Fatalf("shadow did not record: %v", err)
	}
	t.Setenv("RKIT_STOP_VERIFY", "off")
	if stopVerify(obj{"cwd": work, "session_id": "s"}) != 0 {
		t.Fatal("off blocked")
	}
	t.Setenv("RKIT_STOP_VERIFY", "on")
	if err := os.Remove(filepath.Join(work, "change.txt")); err != nil {
		t.Fatal(err)
	}
	if stopVerify(obj{"cwd": work, "session_id": "s"}) != 0 {
		t.Fatal("ran checks on a clean worktree")
	}
	if stopVerify(obj{"cwd": t.TempDir(), "session_id": "s"}) != 0 {
		t.Fatal("ran checks outside a repository")
	}
}
