package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionVerification(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AI_HARNESS_STATE_DIR", t.TempDir())
	t.Setenv("HERDR_ENV", "0")
	t.Setenv("CHECK_RESULT", "0")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
	}
	git("init", "-q", "--template=")
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("check", `#!/bin/sh
[ "$1" = "two words" ] || exit 8
echo test-output-only
exit "$CHECK_RESULT"
`)
	write("changes", "#!/bin/sh\necho changed >> generated\n")
	git("add", ".")
	git("-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false", "commit", "-qm", "initial")
	call := func(code int, args ...string) string {
		t.Helper()
		got := invoke(t, root, candidate, "", append([]string{"session"}, args...)...)
		if got.code != code {
			t.Fatalf("%v: want %d, got %+v", args, code, got)
		}
		return strings.TrimSpace(got.stdout)
	}
	const check = `./check "two words"`
	call(1, "init", filepath.Join(root, "local", "task"), "--run-id", "task", "--kind", "manual", "--objective", "test", "--cwd", root, "--check", check)
	call(1, "new", "invalid", "--check", "   ")
	call(1, "new", "invalid", "--check", check, "--check", "./check 'two words'")
	dir := call(0, "new", "login", "--acceptance", "works offline", "--check", check, "--check", "git diff --check")
	if out := call(0, "list"); !strings.Contains(out, "session verify") || !strings.Contains(out, dir) {
		t.Fatal(out)
	}
	if out := call(10, "verify", dir); !strings.Contains(out, "pending") || !strings.Contains(out, "works offline") {
		t.Fatal(out)
	}
	call(1, "done", dir, "no checks")
	for _, action := range []string{"update", "checkpoint"} {
		call(1, action, dir, "--actor", "coordinator", "--state", "completed", "--summary", "unverified")
	}
	call(1, "verify", dir, "--", "./changes")
	if _, err := os.Stat(filepath.Join(root, "generated")); !os.IsNotExist(err) {
		t.Fatal("executed undeclared command")
	}
	test := func(code int) { t.Helper(); call(code, "verify", dir, "--", "./check", "two words") }
	t.Setenv("AI_HARNESS_RUN_DIR", dir)
	test(1)
	t.Setenv("AI_HARNESS_RUN_DIR", "")
	test(0)
	call(1, "done", dir, "missing second")
	call(0, "verify", dir, "--", "git", "diff", "--check")
	if out := call(0, "verify", dir); !strings.Contains(out, `"ready": true`) {
		t.Fatal(out)
	}
	t.Setenv("CHECK_RESULT", "7")
	test(7)
	call(1, "done", dir, "failed rerun")
	t.Setenv("CHECK_RESULT", "0")
	test(0)
	write("new-file", "new")
	if out := call(10, "verify", dir); !strings.Contains(out, "stale") {
		t.Fatal(out)
	}
	call(1, "done", dir, "worktree changed")
	test(0)
	call(0, "verify", dir, "--", "git", "diff", "--check")
	git("add", "new-file")
	call(1, "done", dir, "index changed")
	test(0)
	call(0, "verify", dir, "--", "git", "diff", "--check")
	call(0, "done", dir, "passed")
	test(1)
	for _, name := range []string{"events.jsonl", "status.json"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || strings.Contains(string(data), "test-output-only") {
			t.Fatalf("unexpected log content in %s: %v", name, err)
		}
	}
	dirty := call(0, "new", "mutating command", "--check", "./changes")
	call(1, "verify", dirty, "--", "./changes")
	call(1, "done", dirty, "worktree changed during check")
	call(0, "cancel", dirty, "stop")
}

func TestVerificationScope(t *testing.T) {
	root := repo(t)
	t.Setenv("AI_HARNESS_STATE_DIR", t.TempDir())
	dir := filepath.Join(t.TempDir(), "scope")
	call := func(cwd string, want int, args ...string) string {
		t.Helper()
		got := invoke(t, cwd, candidate, "", append([]string{"session"}, args...)...)
		if got.code != want {
			t.Errorf("%v: want %d, got %+v", args, want, got)
		}
		return got.stdout
	}
	call(root, 0, "init", dir, "--run-id", "scope", "--kind", "manual", "--objective", "test", "--cwd", ".", "--check", "git diff --check")
	other := t.TempDir()
	if b, err := exec.Command("git", "clone", "-q", "--no-local", root, other).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v %s", err, b)
	}
	call(other, 1, "verify", dir, "--", "git", "diff", "--check")
	call(root, 0, "verify", dir, "--", "git", "diff", "--check")
	before := call(root, 0, "show", dir)
	call(other, 1, "done", dir, "wrong repository")
	for _, action := range []string{"update", "checkpoint"} {
		call(root, 1, action, dir, "--actor", "coordinator", "--state", "completed", "--summary", "retry", "--increment-attempt")
	}
	if after := call(root, 0, "show", dir); before != after {
		t.Fatal("rejected completion changed session state")
	}
	call(root, 0, "update", dir, "--actor", "coordinator", "--state", "running", "--summary", "retry", "--increment-attempt")
	call(root, 1, "done", dir, "previous attempt")
	call(root, 0, "verify", dir, "--", "git", "diff", "--check")
	call(root, 0, "done", dir, "current attempt")
}
