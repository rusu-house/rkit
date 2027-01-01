package dispatch

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"rkit/internal/core"
	"rkit/internal/origin"
	"rkit/internal/run"
	"rkit/internal/shell"
	"rkit/internal/testkit"
)

func TestWorkerCommand(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "agent runner")
	testkit.Command(t, exe, `#!/bin/sh
[ "$1" = worker ] && [ "$3" = "run dir" ] || exit 9
case "$2" in
  start) echo '{"revision":9007199254740993}' ;;
  busy) echo ignored; echo '  worker busy  ' >&2; exit 2 ;;
  failed) echo '  dispatch failed  '; exit 1 ;;
  broken) echo '{"revision":1} trailing' ;;
esac
`)
	got, err := CallWorker(exe, "start", "run dir")
	if err != nil || got["revision"] != json.Number("9007199254740993") {
		t.Fatalf("worker result %v, error %v", got, err)
	}
	for action, want := range map[string]string{"busy": "worker busy", "failed": "dispatch failed"} {
		if _, err := CallWorker(exe, action, "run dir"); err == nil || err.Error() != want {
			t.Errorf("%s: got %v, want %q", action, err, want)
		}
	}
	if _, err := CallWorker(exe, "broken", "run dir"); err == nil || !strings.HasPrefix(err.Error(), "rkit worker:") {
		t.Errorf("expected a worker JSON error, got %v", err)
	}
}

func TestMain(m *testing.M) {
	// The recovery process keeps the environment its test prepared.
	if os.Getenv("RKIT_TEST_RECOVERY") == "" {
		testkit.Isolate()
	}
	os.Exit(m.Run())
}

// No inherited executable can act on a real session. Tests opt into
// immediate receipts with BIND=yes or simulate a late receipt themselves.
const fakeHerdr = `#!/bin/sh
printf '%s %s\n' "$1" "$2" >> "$HOME/calls"
case "$1 $2" in
  "pane split")
    for arg in "$@"; do
      case "$arg" in RKIT_ASSIGNMENT_ID=*|RKIT_RUN_DIR=*|RKIT_ROLE=*|RKIT_WORKER_ID=*) printf '%s\n' "$arg" >> "$HOME/binding";; esac
    done
    echo '{"result":{"pane":{"pane_id":"p"}}}' ;;
  "pane get")
    space=here
    if [ "$3" = "$MOVED_PANE" ]; then space=elsewhere; fi
    printf '{"result":{"pane":{"pane_id":"%s","tab_id":"tab","workspace_id":"%s","terminal_id":"%s"}}}\n' "$3" "$space" "${TERMINAL:-term}" ;;
  "pane process-info") echo '{"result":{"process_info":{"shell_pid":1,"foreground_process_group_id":1}}}' ;;
  "agent get") printf '{"result":{"agent":{"name":"%s","pane_id":"p","terminal_id":"term","agent_status":"%s"}}}\n' "$3" "$ACTIVITY" ;;
  "agent prompt")
    printf '%s' "$4" > "$HOME/prompt"
    if [ "$BIND" = yes ]; then
      while IFS= read -r pair; do export "$pair"; done < "$HOME/binding"
      case "$4" in *"$RKIT_ASSIGNMENT_ID"*) ;; *) exit 1;; esac
      printf '{"session_id":"bound","hook_event_name":"UserPromptSubmit","prompt":"[HERDR-WORKER] Assignment %s."}\n' "$RKIT_ASSIGNMENT_ID" | HERDR_PANE_ID=p rkit run-lifecycle > "$HOME/guide" || exit 1
    fi ;;
  *) echo '{}' ;;
esac
`

const fakeCodex = `#!/bin/sh
case "$*" in *" mcp list --json") echo '[]' ;; *) exit 2 ;; esac
`

func storeRecord(t *testing.T, dir, file string, v object) {
	t.Helper()
	if err := core.AtomicJSON(filepath.Join(dir, file), v); err != nil {
		t.Fatal(err)
	}
}

func dispatchFixture(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"HOME": root, "PATH": root, "HERDR_ENV": "0", "CODEX_HOME": filepath.Join(root, ".codex"),
		"RKIT_ROOT": root, "RKIT_CONFIG": "", "XDG_CONFIG_HOME": root, "RKIT_STATE_DIR": root,
		"RKIT_RECEIPT_SECONDS": "0", "RKIT_CALLER_SESSION": "", "RKIT_LAZY_TERMINAL": "",
		"CLAUDE_CODE_SESSION_ID": "", "CODEX_THREAD_ID": "", "TERMINAL": "term", "MOVED_PANE": "", "ACTIVITY": "working", "BIND": "",
	} {
		t.Setenv(k, v)
	}
	for name, script := range map[string]string{"herdr": fakeHerdr, "codex": fakeCodex} {
		testkit.Command(t, filepath.Join(root, name), script)
	}
	dir := filepath.Join(root, "runs", "ledger", "test")
	route := object{"kind": "codex", "role": "planner", "write": false, "brief": "Read {run_json}", "hooks_required": false}
	storeRecord(t, dir, "run.json", object{"run_id": "test", "mode": "execution", "cwd": root, "trigger": object{"worker_routing": route}})
	storeRecord(t, dir, "status.json", object{"state": "queued", "revision": 1, "attempt": 0})
	return dir
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDispatchRecoversAfterLateReceiptWithoutSendingTwice(t *testing.T) {
	dir := dispatchFixture(t)
	argv := []string{dir, "--role", "planner", "--coordinator-pane", "owner", "--split-pane", "owner"}
	t.Setenv("ACTIVITY", "unknown")
	if _, code, err := Execute("start", argv); code != 1 || err == nil {
		t.Fatalf("missing receipt: %d %v", code, err)
	}
	s, err := run.Status(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := core.Obj(s["worker"])
	if s["state"] != "blocked" || w["dispatch_phase"] != "started" || len(core.Array(s["inbox_messages"])) != 1 {
		t.Fatalf("after timeout: %v", s)
	}
	id := core.Str(w["assignment_id"])
	if id == "" || !strings.Contains(readFile(t, filepath.Join(os.Getenv("HOME"), "prompt")), "割り当て "+id+"。Read "+dir+"/run.json") {
		t.Fatal("prompt lacks assignment identity")
	}
	s["worker_session"] = object{"assignment_id": id, "session_id": "bound"}
	storeRecord(t, dir, "status.json", s)
	v, code, err := Execute("start", argv)
	if err != nil || code != 0 || core.Obj(v)["dispatch_phase"] != "assigned" {
		t.Fatalf("resume: %v %d %v", v, code, err)
	}
	s, err = run.Status(dir)
	if err != nil || s["state"] != "running" || core.Int(s["attempt"], 0) != 1 {
		t.Fatalf("resumed: %v %v", s, err)
	}
	if _, _, err = Execute("start", argv); err == nil {
		t.Fatal("replaced a live worker")
	}
	if _, _, err = Execute("resend", []string{dir, "--expected-assignment", id}); err != nil {
		t.Fatal(err)
	}
	calls := readFile(t, filepath.Join(os.Getenv("HOME"), "calls"))
	for _, call := range []string{"pane split", "agent start", "agent prompt"} {
		if strings.Count(calls, call) != 1 {
			t.Fatalf("expected one %s:\n%s", call, calls)
		}
	}
}

func TestPlacementStaysInSessionWorkspace(t *testing.T) {
	dir := dispatchFixture(t)
	root := os.Getenv("HOME")
	t.Setenv("RKIT_CALLER_SESSION", "caller")
	if err := origin.RegisterLaunch("caller", `{"pane_id":"owner","terminal_id":"term"}`); err != nil {
		t.Fatal(err)
	}
	argv := []string{dir, "--role", "planner", "--split-pane", "anchor"}
	reject := func(code int, reason string) {
		t.Helper()
		_, got, err := Execute("start", argv)
		if got != code || err == nil || err.Error() != reason {
			t.Fatalf("got %d, %v; want %d, %s", got, err, code, reason)
		}
	}
	t.Setenv("MOVED_PANE", "anchor")
	reject(2, "Select a pane in this session's workspace")

	// The panes can move after the request is validated but before placement.
	t.Setenv("MOVED_PANE", "")
	r := request{dir: dir, split: "anchor"}
	if err := r.findCoordinator(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TERMINAL", "replacement")
	if err := r.place(root, object{"cwd": root}, nil); err == nil || err.Error() != "Session terminal changed before worker placement" {
		t.Fatalf("replaced coordinator: %v", err)
	}
	t.Setenv("TERMINAL", "term")
	t.Setenv("MOVED_PANE", "anchor")
	if err := r.place(root, object{"cwd": root}, nil); err == nil || err.Error() != "Split target moved to another workspace" {
		t.Fatalf("moved target: %v", err)
	}
	if calls := readFile(t, filepath.Join(root, "calls")); strings.Contains(calls, "pane split") {
		t.Fatalf("split before verification:\n%s", calls)
	}

	// Keep the new pane on record so retries cannot start a second worker.
	t.Setenv("MOVED_PANE", "p")
	reject(1, "Worker must start in the session's original workspace")
	status, err := run.Status(dir)
	if err != nil || status["state"] != "blocked" || core.Obj(status["worker"])["pane_id"] != "p" {
		t.Fatalf("missing placement: %v, %v", status, err)
	}
	reject(1, "Saved worker belongs to another workspace")
	calls := readFile(t, filepath.Join(root, "calls"))
	if strings.Count(calls, "pane split") != 1 || strings.Contains(calls, "agent start") || strings.Contains(calls, "agent prompt") {
		t.Fatalf("started or duplicated a worker outside the session:\n%s", calls)
	}
}

func TestResendFences(t *testing.T) {
	dir := dispatchFixture(t)
	w := object{"assignment_id": "a", "name": "w", "pane_id": "p", "terminal_id": "term", "dispatch_phase": "started", "kind": "codex", "role": "planner"}
	storeRecord(t, dir, "status.json", object{"state": "running", "revision": 4, "attempt": 1, "worker": w})
	argv := []string{dir, "--expected-assignment", "a"}
	guard, err := claim(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = Execute("resend", argv); err == nil || !strings.Contains(err.Error(), "already claimed") {
		t.Errorf("unfenced claim: %v", err)
	}
	guard.Close()
	if _, _, err = Execute("resend", []string{dir, "--expected-assignment", "b"}); !errors.Is(err, errWrongAssignment) {
		t.Fatalf("identity: %v", err)
	}
	t.Setenv("TERMINAL", "replacement")
	if _, _, err = Execute("resend", argv); err == nil || !strings.Contains(err.Error(), "terminal changed") {
		t.Errorf("replaced terminal: %v", err)
	}
	if calls := readFile(t, filepath.Join(os.Getenv("HOME"), "calls")); strings.Contains(calls, "agent prompt") {
		t.Error(calls)
	}
}

func TestWriterExclusion(t *testing.T) {
	root := t.TempDir()
	tree := filepath.Join(root, "tree")
	current := filepath.Join(root, "current")
	w := object{"name": "writer", "write": true, "dispatch_phase": "reserved", "cwd": tree}
	s := object{"state": "running", "updated_at": "2000-01-01T00:00:00Z", "worker": w}
	for _, tc := range []struct{ phase, target, owner string }{
		{"reserved", tree, ""}, {"started", tree + "/src", "writer"}, {"assigned", root, "writer"}, {"assigned", tree + "-other", ""},
	} {
		w["dispatch_phase"] = tc.phase
		storeRecord(t, filepath.Join(root, "active"), "status.json", s)
		if owner, err := liveWriter(current, tc.target); err != nil || owner != tc.owner {
			t.Errorf("%+v: %q %v", tc, owner, err)
		}
	}
}

func TestCICannotWriteToRepository(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "project")
	dir := filepath.Join(root, "run")
	for _, tc := range []struct {
		dir, cwd     string
		worktree, ok bool
	}{
		{dir, dir, false, true}, {dir, dir, true, false}, {dir, repo, false, false}, {repo + "/run", repo + "/run", false, false},
	} {
		err := validateCI("codex", "ci-manager", tc.dir, repo, tc.cwd, tc.worktree)
		if (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

func TestBusyShellCanBeRetried(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	const script = `#!/bin/sh
echo '{"result":{"process_info":{"shell_pid":1,"foreground_process_group_id":2}}}'
`
	testkit.Command(t, filepath.Join(bin, "herdr"), script)
	if err := waitShell("test-pane", 0); !errors.Is(err, errShellBusy) || !strings.Contains(err.Error(), "test-pane") {
		t.Fatalf("unexpected busy shell result: %v", err)
	}
}

func TestPromptRejectsUnrelatedRkit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := core.InstalledBin(home)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	got, err := quotedExe()
	if err != nil || got != shell.Quote(self) {
		t.Fatalf("quotedExe: %q, %v", got, err)
	}
}
