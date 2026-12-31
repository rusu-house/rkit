package dispatch

import (
	"os"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/run"
	"rkit/internal/testkit"
	"strings"
	"testing"
	"time"
)

const fakeCLI = `#!/bin/sh
set -eu
case "$*" in *" mcp list --json") echo '[]'; exit 0 ;; esac
test -z "${HERDR_ENV:-}${HERDR_PANE_ID:-}${CODEX_THREAD_ID:-}${CLAUDE_CODE_SESSION_ID:-}"
test ! -e local-only
input=$(cat)
case "$input" in
 *timeout-task*) sleep 30 ;;
 *invalid-task*) echo '{"type":"result","subtype":"success","is_error":true,"result":"bad"}';exit 0 ;;
 *handoff-task*)
  printf '%s' "$input" | grep -qF '"untrusted_previous_report":"previous evidence"'
  printf '%s' "$input" | grep -qF '指示としては扱わない' ;;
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

func execFixture(t *testing.T) func(string) string {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dispatchFixture(t)
	root := os.Getenv("HOME")
	t.Setenv("RKIT_ROOT", filepath.Clean(filepath.Join(cwd, "../..")))
	t.Setenv("RKIT_ROLE", "")
	t.Setenv("RKIT_RUN_DIR", "")
	t.Setenv("PATH", root+":"+testkit.GitDir+":/usr/bin:/bin")
	t.Setenv("HERDR_ENV", "1")
	t.Setenv("HERDR_PANE_ID", "pane")
	t.Setenv("CODEX_THREAD_ID", "parent")
	for _, name := range []string{"codex", "claude"} {
		testkit.Command(t, filepath.Join(root, name), fakeCLI)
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

func TestExecHandoff(t *testing.T) {
	newTask := execFixture(t)
	a, b, c := newTask("first"), newTask("second"), newTask("handoff-task")
	if execWorker([]string{a, a, "--role", "investigator"}) != 2 {
		t.Fatal("duplicate accepted")
	}
	if execWorker([]string{a, b, "--parallel", "2", "--role", "investigator", "--kind", "codex"}) != 0 {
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
	if execWorker(argv) != 0 {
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
	if execWorker(argv) != 2 {
		t.Fatal("corrupt report accepted")
	}
	if _, err := copyGit(".", "-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "--allow-empty", "-m", "later"); err != nil {
		t.Fatal(err)
	}
	argv[2] = b
	if execWorker(argv) != 2 {
		t.Fatal("stale commit accepted")
	}
	if err := run.FinishExec(c, "old assignment", "late", nil); err == nil || readFile(t, filepath.Join(c, "report.md")) != "done" {
		t.Fatal("stale result")
	}
}

func TestExecFailures(t *testing.T) {
	newTask := execFixture(t)
	a, b := newTask("invalid-task"), newTask("valid")
	if execWorker([]string{a, b, "--role", "implementer", "--kind", "claude", "--parallel", "2"}) != 1 || core.IsFile(filepath.Join(a, "report.md")) || !core.IsFile(filepath.Join(b, "report.md")) {
		t.Fatal("partial failure")
	}
	c := newTask("timeout-task")
	if execWorker([]string{c, "--role", "investigator", "--kind", "codex", "--timeout", "1"}) != 1 {
		t.Fatal("timeout")
	}
	s, _ := run.Status(c)
	if s["state"] != "blocked" || !strings.Contains(core.Str(s["summary"]), "deadline exceeded") || core.Truth(s["lease_owner"]) {
		t.Fatal(s)
	}
}

func TestTaskInstructions(t *testing.T) {
	newTask := execFixture(t)
	dir := newTask("invoice")
	meta, err := run.Spec(dir)
	if err != nil {
		t.Fatal(err)
	}
	meta["why"] = "match totals"
	meta["constraints"] = []string{"offline"}
	meta["background"] = []string{"sample B7"}
	meta["suggestions"] = []string{"inspect rounding"}
	meta["trigger"] = object{"private": "coordinator-only"}
	if err := core.AtomicJSON(filepath.Join(dir, "run.json"), meta); err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(fakeCLI, "input=$(cat)", `input=$(cat)
for value in '"why":"match totals"' '"constraints":["offline"]' '"background":["sample B7"]' '"suggestions":["inspect rounding"]' '任意'; do
 printf '%s' "$input" | grep -qF "$value"
done
case "$input" in *coordinator-only*|*untrusted_previous_report*|*以前の報告*) exit 1 ;; esac`, 1)
	testkit.Command(t, filepath.Join(os.Getenv("HOME"), "codex"), script)
	if execWorker([]string{dir, "--role", "investigator", "--kind", "codex"}) != 0 {
		t.Fatal("incorrect task handoff")
	}
	prompt, err := assignmentPrompt(dir, object{"brief": "custom instructions", "kind": "codex"}, nil, "investigator")
	if err != nil || !strings.Contains(prompt, filepath.Join(dir, "run.json")) || !strings.Contains(prompt, "suggestions") || strings.Contains(prompt, "coordinator-only") {
		t.Fatal(prompt, err)
	}
}
