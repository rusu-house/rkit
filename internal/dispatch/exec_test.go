package dispatch

import (
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/run"
	"strings"
	"testing"
	"time"
)

const fakeNative = `#!/bin/sh
set -eu
case "$*" in *" mcp list --json") echo '[]'; exit 0 ;; esac
test -z "${HERDR_ENV:-}${HERDR_PANE_ID:-}${CODEX_THREAD_ID:-}${CLAUDE_CODE_SESSION_ID:-}"
test ! -e local-only
input=$(cat)
case "$input" in
 *timeout-task*) sleep 30 ;;
 *invalid-task*) echo '{"type":"result","subtype":"success","is_error":true,"result":"bad"}';exit 0 ;;
 *handoff-task*) echo "$input" | grep -q 'previous evidence' ;;
esac
case "$0" in
 */codex)
 case "$*" in *"-a never "*"default_permissions="*"-c approval_policy=never exec --ephemeral --json -"*) ;; *) exit 2;; esac
 echo '{"type":"item.completed","item":{"type":"agent_message","text":"previous evidence"}}'
 echo '{"type":"turn.completed"}' ;;
 */claude)
 case "$*" in *"--settings "*"--permission-mode dontAsk"*"--print --output-format json"*) ;; *) exit 3;; esac
 echo edit > change
 echo '{"type":"result","subtype":"success","is_error":false,"result":"done"}' ;;
esac
`

func nativeFixture(t *testing.T) func(string) string {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	git, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	dispatchFixture(t)
	root := os.Getenv("HOME")
	t.Setenv("RKIT_ROOT", filepath.Clean(filepath.Join(cwd, "../..")))
	t.Setenv("RKIT_ROLE", "")
	t.Setenv("RKIT_RUN_DIR", "")
	t.Setenv("PATH", root+":"+strings.TrimSpace(string(git))+":/usr/bin:/bin")
	t.Setenv("HERDR_ENV", "1")
	t.Setenv("HERDR_PANE_ID", "pane")
	t.Setenv("CODEX_THREAD_ID", "parent")
	for _, name := range []string{"codex", "claude"} {
		if err = os.WriteFile(filepath.Join(root, name), []byte(fakeNative), 0700); err != nil {
			t.Fatal(err)
		}
	}
	repo := filepath.Join(root, "repo")
	if err = os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(cwd); err != nil {
			t.Fatal(err)
		}
	})
	for _, argv := range [][]string{{"init", "--template="}, {"-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "--allow-empty", "-m", "base"}} {
		if _, err = copyGit(repo, argv...); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.WriteFile("local-only", nil, 0600); err != nil {
		t.Fatal(err)
	}
	return func(name string) string {
		dir := filepath.Join(root, "runs", "manual", name)
		if _, e := run.Init(dir, map[string][]string{"--run-id": {name}, "--kind": {"task"}, "--objective": {name}, "--cwd": {repo}}); e != nil {
			t.Fatal(e)
		}
		return dir
	}
}

func TestNativeHandoff(t *testing.T) {
	newTask := nativeFixture(t)
	a, b, c := newTask("first"), newTask("second"), newTask("handoff-task")
	if nativeExec([]string{a, a, "--role", "investigator"}) != 2 {
		t.Fatal("duplicate accepted")
	}
	if nativeExec([]string{a, b, "--parallel", "2", "--role", "investigator", "--kind", "codex"}) != 0 {
		t.Fatal("parallel investigation")
	}
	first, _ := run.Status(a)
	second, _ := run.Status(b)
	entry := (observed{a, first, run.Inspect(first)}).entry(time.Now())
	if entry["checkout"] != core.Obj(first["worker"])["cwd"] || entry["worker"] != "codex" || strings.Contains(core.Compact(entry), "follow-up") {
		t.Fatal(entry)
	}
	if first["state"] != "blocked" || !run.Inspect(first).News || core.Obj(first["worker"])["cwd"] == core.Obj(second["worker"])["cwd"] {
		t.Fatal(first, second)
	}
	argv := []string{c, "--from", a, "--role", "implementer", "--kind", "claude"}
	if nativeExec(argv) != 0 {
		t.Fatal("handoff failed")
	}
	s, _ := run.Status(c)
	tree := core.Str(core.Obj(s["worker"])["cwd"])
	if readFile(t, filepath.Join(tree, "change")) != "edit\n" || core.IsFile("change") || core.IsFile(filepath.Join(os.Getenv("HOME"), "calls")) {
		t.Fatal("isolation")
	}
	if err := os.WriteFile(filepath.Join(a, "report.md"), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if nativeExec(argv) != 2 {
		t.Fatal("corrupt report accepted")
	}
	if _, err := copyGit(".", "-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "--allow-empty", "-m", "later"); err != nil {
		t.Fatal(err)
	}
	argv[2] = b
	if nativeExec(argv) != 2 {
		t.Fatal("stale commit accepted")
	}
	if err := run.FinishNative(c, "old assignment", "late", nil); err == nil || readFile(t, filepath.Join(c, "report.md")) != "done" {
		t.Fatal("stale result")
	}
}

func TestNativeFailures(t *testing.T) {
	newTask := nativeFixture(t)
	a, b := newTask("invalid-task"), newTask("valid")
	if nativeExec([]string{a, b, "--role", "implementer", "--kind", "claude", "--parallel", "2"}) != 1 || core.IsFile(filepath.Join(a, "report.md")) || !core.IsFile(filepath.Join(b, "report.md")) {
		t.Fatal("partial failure")
	}
	c := newTask("timeout-task")
	if nativeExec([]string{c, "--role", "investigator", "--kind", "codex", "--timeout", "1"}) != 1 {
		t.Fatal("timeout")
	}
	s, _ := run.Status(c)
	if s["state"] != "blocked" || !strings.Contains(core.Str(s["summary"]), "deadline exceeded") || core.Truth(s["lease_owner"]) {
		t.Fatal(s)
	}
}
