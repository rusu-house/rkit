package pr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"rkit/internal/core"
	"rkit/internal/review"
	"rkit/internal/testkit"
)

// A private bare repository and a stub srt exercise the whole command without
// a credential helper, a network transport, or a real sandbox.
func TestLand(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("HOME", root)
	t.Setenv("TMPDIR", root)
	t.Setenv("RKIT_STATE_DIR", filepath.Join(root, "state"))
	t.Setenv("PATH", root+":"+testkit.GitDir)
	t.Setenv("GH_TOKEN", "fixture")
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
	write(filepath.Join(tree, "notes.txt"), "draft\n")
	land("Commit worktree changes", base)
	if err := os.Remove(filepath.Join(tree, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	recipe := filepath.Join(tree, ".claude/skills/verify/SKILL.md")
	if err := os.MkdirAll(filepath.Dir(recipe), 0o755); err != nil {
		t.Fatal(err)
	}
	write(recipe, "recipe\n")
	land("No checks configured", base)
	run(tree, "config", "rkit.check", "broken")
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
test -z "$GH_TOKEN" && test "$TMPDIR" = "$CLAUDE_CODE_TMPDIR" || exit 3
echo "$4"
if test "$4" = generate; then echo generated > README.md; : > .git; exit; fi
test "$4" = "make 'two words'" || test "$4" = "make lint"
`
	testkit.Command(t, filepath.Join(root, "srt"), stub)
	land("Sandbox check failed: broken", base)
	land("Sandbox check failed: false", base, "--check", "make lint", "--check", "false")
	land("", base, "--dry-run", "--check", `make "two words"`, "--check", "make lint")
	run(tree, "config", "rkit.check", "make lint")
	land("", head)
	land("already on main", head)
	files, err := filepath.Glob(filepath.Join(ledger, "land", "*", "land.json"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	record, err := core.Object(files[len(files)-1])
	if err != nil || record["state"] != "landed" || record["landed"] != head || record["review_run"] != dir || core.Compact(record["checks"]) != `[{"command":"make lint","source":"git config rkit.check"}]` || record["reviewed_base"] != base {
		t.Fatal(record, err)
	}

	run(tree, "switch", "-q", "-c", "policy")
	if err := os.Mkdir(filepath.Join(tree, ".rkit"), 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(tree, ".rkit/verification.json"), `{"mode":"enforce","checks":["make lint"],"inputs":["README.md"]}`)
	write(filepath.Join(tree, "README.md"), "before\n")
	run(tree, "add", ".rkit/verification.json", "README.md")
	run(tree, "commit", "-q", "-m", "policy")
	run(tree, "push", "-q", "origin", "policy:main")
	policy := run(tree, "rev-parse", "HEAD")
	run(tree, "switch", "-q", "-c", "docs")
	write(filepath.Join(tree, "README.md"), "after\n")
	run(tree, "commit", "-q", "-am", "docs")
	land("Verification input differs in the index: README.md", policy)

	run(tree, "switch", "-q", "-c", "notes", "policy")
	if err := os.Mkdir(filepath.Join(tree, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(tree, "docs/notes.md"), "note\n")
	run(tree, "add", "docs/notes.md")
	run(tree, "commit", "-q", "-m", "notes")
	land("A check changed verification input README.md", policy, "--check", "generate", "--check", "make lint")
	run(tree, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/old")
	land("requires main as the default branch", policy)
}
