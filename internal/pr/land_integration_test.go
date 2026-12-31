package pr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"rkit/internal/core"
	"rkit/internal/run"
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
	mustGit(t, root, "init", "-q", "--template=", "--bare", "-b", "main", origin)
	mustGit(t, root, "init", "-q", "--template=", "-b", "main", tree)
	mustGit(t, tree, "config", "user.name", "fixture")
	mustGit(t, tree, "config", "user.email", "tester@example.invalid")
	mustGit(t, tree, "remote", "add", "origin", origin)
	mustGit(t, tree, "commit", "-q", "--allow-empty", "-m", "base")
	base := mustGit(t, tree, "rev-parse", "HEAD")
	mustGit(t, tree, "push", "-q", "origin", "main")
	mustGit(t, tree, "switch", "-q", "-c", "feature")
	write(filepath.Join(tree, "file.txt"), "changed\n")
	mustGit(t, tree, "add", "file.txt")
	mustGit(t, tree, "commit", "-q", "-m", "change")
	head := mustGit(t, tree, "rev-parse", "HEAD")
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
		if got := mustGit(t, origin, "rev-parse", "main"); got != remote {
			t.Fatalf("origin main: %s, want %s", got, remote)
		}
		if got := mustGit(t, tree, "worktree", "list"); strings.Contains(got, "\n") {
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
	mustGit(t, tree, "config", "rkit.check", "broken")
	land("Review incomplete", base)
	ledger := run.RepoDir("example/demo")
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
	mustGit(t, tree, "config", "rkit.check", "make lint")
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

	mustGit(t, tree, "switch", "-q", "-c", "policy")
	if err := os.Mkdir(filepath.Join(tree, ".rkit"), 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(tree, ".rkit/verification.json"), `{"mode":"enforce","checks":["make lint"],"inputs":["README.md"]}`)
	write(filepath.Join(tree, "README.md"), "before\n")
	mustGit(t, tree, "add", ".rkit/verification.json", "README.md")
	mustGit(t, tree, "commit", "-q", "-m", "policy")
	mustGit(t, tree, "push", "-q", "origin", "policy:main")
	policy := mustGit(t, tree, "rev-parse", "HEAD")
	mustGit(t, tree, "switch", "-q", "-c", "docs")
	write(filepath.Join(tree, "README.md"), "after\n")
	mustGit(t, tree, "commit", "-q", "-am", "docs")
	land("Verification input differs in the index: README.md", policy)

	mustGit(t, tree, "switch", "-q", "-c", "notes", "policy")
	if err := os.Mkdir(filepath.Join(tree, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(tree, "docs/notes.md"), "note\n")
	mustGit(t, tree, "add", "docs/notes.md")
	mustGit(t, tree, "commit", "-q", "-m", "notes")
	land("A check changed verification input README.md", policy, "--check", "generate", "--check", "make lint")
	mustGit(t, tree, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/old")
	land("requires main as the default branch", policy)
}
