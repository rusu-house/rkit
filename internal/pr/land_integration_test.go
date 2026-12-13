package pr

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ai-harness/internal/core"
	"ai-harness/internal/review"
)

// A private bare repository and a stub srt exercise the whole command without
// a credential helper, a network transport, or a real sandbox.
func TestLand(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for _, pair := range os.Environ() {
		key, _, _ := strings.Cut(pair, "=")
		if strings.HasPrefix(key, "GIT_") {
			t.Setenv(key, "")
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("HOME", root)
	t.Setenv("TMPDIR", root)
	t.Setenv("AI_HARNESS_STATE_DIR", filepath.Join(root, "state"))
	t.Setenv("PATH", root)
	t.Setenv("GH_TOKEN", "fixture")
	if err := os.Symlink(git, filepath.Join(root, "git")); err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) string {
		t.Helper()
		s, err := gitText(dir, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return s
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	save := func(dir, name string, value object) {
		t.Helper()
		if err := core.AtomicJSON(filepath.Join(dir, name+".json"), value); err != nil {
			t.Fatal(err)
		}
	}
	origin := filepath.Join(root, "github.com", "example", "demo.git")
	tree := filepath.Join(root, "worker")
	run(root, "init", "-q", "--template=", "--bare", "-b", "main", origin)
	run(root, "init", "-q", "--template=", "-b", "main", tree)
	run(tree, "config", "user.name", "fixture")
	run(tree, "config", "user.email", "tester@example.invalid")
	run(tree, "remote", "add", "origin", origin)
	run(tree, "commit", "-q", "--allow-empty", "-m", "base")
	base := run(tree, "rev-parse", "HEAD")
	run(tree, "push", "-q", "origin", "main")
	run(tree, "switch", "-q", "-c", "feature")
	write(filepath.Join(tree, "file.txt"), "changed\n")
	run(tree, "add", "file.txt")
	run(tree, "commit", "-q", "-m", "change")
	head := run(tree, "rev-parse", "HEAD")
	land := func(want, remote string, flags ...string) {
		t.Helper()
		code, err := landCLI(append([]string{tree}, flags...))
		if want == "" {
			if code != 0 || err != nil {
				t.Fatalf("land: %d %v", code, err)
			}
		} else if code != 1 || err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("want refusal %q, got %d %v", want, code, err)
		}
		if got := run(origin, "rev-parse", "main"); got != remote {
			t.Fatalf("origin main: %s, want %s", got, remote)
		}
		if got := run(tree, "worktree", "list"); strings.Contains(got, "\n") {
			t.Fatal("left worktree", got)
		}
		if paths, err := filepath.Glob(filepath.Join(root, "ahl-*")); err != nil || len(paths) != 0 {
			t.Fatal(paths, err)
		}
	}
	land("Review incomplete", base)
	ledger := review.Ledger("example/demo")
	dir := filepath.Join(ledger, "review-1")
	children := object{}
	for _, kind := range []string{"claude", "codex"} {
		child := filepath.Join(dir, kind)
		children[kind] = object{"run_dir": child}
		save(child, "status", object{"state": "completed", "worker": object{"kind": kind}})
		write(filepath.Join(child, "report.md"), "ok\n")
	}
	save(dir, "run", object{"mode": "coordination", "trigger": object{"type": "local.review", "branch": "feature", "head": head, "base_sha": base}})
	save(dir, "status", object{"state": "completed", "children": children})
	land("Missing srt", base)
	const stub = `#!/bin/sh
test "$1" = --settings && test -f "$2" && test "$3" = -c || exit 2
test -z "$GH_TOKEN" && test "$TMPDIR" = "$CLAUDE_CODE_TMPDIR" && test -d "$CODEX_HOME" || exit 3
echo "$4"
test "$4" = "make check"
`
	if err := os.WriteFile(filepath.Join(root, "srt"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	run(tree, "config", "ai-harness.landCheck", "broken")
	land("Sandbox check failed", base)
	run(tree, "config", "--unset", "ai-harness.landCheck")
	land("", base, "--dry-run")
	land("", head)
	land("already on main", head)
	files, err := filepath.Glob(filepath.Join(ledger, "land", "*", "land.json"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	record, err := core.Object(files[len(files)-1])
	if err != nil || record["state"] != "landed" || record["landed"] != head || record["review_run"] != dir || record["reviewed_base"] != base {
		t.Fatal(record, err)
	}
}
