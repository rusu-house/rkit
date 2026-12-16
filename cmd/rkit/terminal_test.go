package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"rkit/internal/config"
	"rkit/internal/testkit"
	"strings"
	"testing"
)

// Only the launcher has an ancestor in a pane. After exec the fake agent
// simulates a daemon, with the hook and tools detached from that shell.
func terminalFixture(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"HOME": dir, "PATH": dir, "CODEX_HOME": dir, "RKIT_STATE_DIR": dir,
		"HERDR_ENV": "1", "HERDR_PANE_ID": "retired", "HERDR_WORKSPACE_ID": "old",
		"RKIT_POLL_SCALE": "0.001", "CLI": rkitBinary, "OWNER": "new",
		"CODEX_THREAD_ID": "", "CLAUDE_CODE_SESSION_ID": "", "OLD": "", "TERM_ID": "", "LAUNCH_ONLY": "", "RKIT_PROBE_DIR": "",
	} {
		testkit.Setenv(t, k, v)
	}
	for name, script := range map[string]string{
		"ps": `echo "$PPID 1"`,
		"herdr": `
pane() { printf '{"pane_id":"%s","terminal_id":"%s","tab_id":"tab","workspace_id":"ws"}' "$1" "$2"; }
case "$1 $2" in
"pane process-info")
    [ "$4" = "$OWNER" ] || exit 1
    printf '{"result":{"process_info":{"shell_pid":%s}}}' "$PPID" ;;
"pane get")
    [ "$3" = new ] || [ "$3" = "$OLD" ] || exit 1
    printf '{"result":{"pane":'
    if [ "$3" = new ]; then pane new "${TERM_ID:-new-term}"; else pane "$3" old-term; fi
    printf '}}' ;;
"pane list")
    [ "$OLD" != offline ] || exit 1
    printf '{"result":{"panes":['
    pane new "${TERM_ID:-new-term}"
    case "$OLD" in
        broken) printf ',{}' ;;
        duplicate) printf ','; pane other new-term ;;
        "") ;;
        *) printf ','; pane "$OLD" old-term ;;
    esac
    printf ']}}' ;;
"agent list") echo '{"result":{"agents":[]}}' ;;
"pane report-metadata") ;;
*) exit 1 ;;
esac`,
		"codex": `
if [ "$1" = --version ]; then echo version >> "$CODEX_HOME/calls"; echo fixture; exit; fi
if [ -n "${RKIT_PROBE_DIR:-}" ]; then
    echo probe >> "$CODEX_HOME/calls"
    [ -z "${FAIL_PROBE:-}" ] || exit 1
    for e in SessionStart UserPromptSubmit PreToolUse PostToolUse Stop; do
        printf '{"session_id":"probe","executable":"%s"}' "$CLI" > "$RKIT_PROBE_DIR/$e.json"
    done
    exit
fi
if [ -n "${LAUNCH_ONLY:-}" ]; then echo launch >> "$CODEX_HOME/calls"; exit 0; fi
case " $* " in *" --no-daemon "*) ;; *) exit 51 ;; esac
export OWNER=detached CODEX_THREAD_ID=chat
echo '{"hook_event_name":"SessionStart","source":"resume","session_id":"chat"}' | "$CLI" codex-hook
exec "$CLI" inbox "$CODEX_HOME/job" list`,
		"claude": `printf '%s %s' "${RKIT_LAZY_TERMINAL:-none}" "${RKIT_LAUNCH_TERMINAL:-none}"`,
	} {
		path := filepath.Join(dir, name)
		testkit.Command(t, path, "#!/bin/sh\nset -e\n"+script+"\n")
	}
	writeHookFixture(t, dir, rkitBinary+" codex-hook")
	return dir
}

func writeHookFixture(t *testing.T, dir, command string) string {
	t.Helper()
	groups := map[string]any{}
	for _, event := range []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop"} {
		groups[event] = []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "statusMessage": "rkit-managed", "command": command}}}}
	}
	data, err := json.Marshal(map[string]any{"hooks": groups})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hooks.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	trust, ok := config.UpdateTrust("", filepath.Join(dir, "hooks.json"), groups, nil, func(map[string]any) bool { return true }, func(string) bool { return false })
	if !ok {
		t.Fatal("fixture trust")
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(trust), 0600); err != nil {
		t.Fatal(err)
	}
	return trust
}

func TestResumeHerdr(t *testing.T) {
	t.Parallel()
	dir := terminalFixture(t)
	job := filepath.Join(dir, "job")
	call := func(code int, args ...string) result {
		t.Helper()
		got := invoke(t, dir, rkitBinary, "", args...)
		if got.code != code {
			t.Fatalf("%v: %+v", args, got)
		}
		return got
	}
	call(0, "session", "init", job, "--run-id", "job", "--kind", "review", "--objective", "check", "--cwd", dir, "--session-id", "chat", "--coordinator-pane", "old")
	testkit.Setenv(t, "OWNER", "old")
	testkit.Setenv(t, "OLD", "old")
	call(0, "layout", "session", "bind", "chat")
	testkit.Setenv(t, "OWNER", "new")
	testkit.Setenv(t, "OLD", "moved")
	resume := []string{"resume", "alias", "--agent", "codex"}
	call(2, resume...)
	// The owner moved to another pane and remains reachable.
	testkit.Setenv(t, "CODEX_THREAD_ID", "chat")
	testkit.Setenv(t, "OWNER", "detached")
	call(0, "inbox", job, "list")
	testkit.Setenv(t, "OWNER", "new")
	testkit.Setenv(t, "HERDR_PANE_ID", "new")
	testkit.Setenv(t, "OLD", "offline")
	call(2, resume...)
	for _, state := range []string{"broken", "duplicate"} {
		testkit.Setenv(t, "OLD", state)
		call(2, resume...)
	}
	testkit.Setenv(t, "OLD", "")
	if got := call(0, resume...); strings.TrimSpace(got.stdout) != "[]" {
		t.Fatalf("resume: %+v", got)
	}
	// A tool invoked by the daemon can use the verified receipt alone.
	testkit.Setenv(t, "OWNER", "detached")
	call(0, "inbox", job, "list")
	testkit.Setenv(t, "CODEX_THREAD_ID", "alias")
	call(2, "inbox", job, "--session-id", "chat", "list")
	testkit.Setenv(t, "CODEX_THREAD_ID", "chat")
	testkit.Setenv(t, "TERM_ID", "reused")
	call(2, "inbox", job, "list")
}

func TestResumeHerdrLazy(t *testing.T) {
	t.Parallel()
	dir := terminalFixture(t)
	job := filepath.Join(dir, "job")
	check := func(code int, args ...string) {
		t.Helper()
		if got := invoke(t, dir, rkitBinary, "", args...); got.code != code {
			t.Fatalf("%v: %+v", args, got)
		}
	}
	check(0, "session", "init", job, "--run-id", "job", "--kind", "review", "--objective", "check", "--cwd", dir, "--session-id", "chat", "--coordinator-pane", "new")
	testkit.Setenv(t, "OWNER", "old")
	testkit.Setenv(t, "OLD", "old")
	check(0, "layout", "session", "bind", "chat")
	testkit.Setenv(t, "CODEX_THREAD_ID", "chat")
	testkit.Setenv(t, "RKIT_LAZY_TERMINAL", "1")
	testkit.Setenv(t, "OWNER", "new")
	check(2, "inbox", job, "list")
	testkit.Setenv(t, "OLD", "")
	testkit.Setenv(t, "OWNER", "detached")
	check(2, "inbox", job, "list")
	testkit.Setenv(t, "OWNER", "new")
	check(0, "inbox", job, "list")
	testkit.Setenv(t, "CODEX_THREAD_ID", "another")
	check(2, "inbox", job, "--session-id", "chat", "list")
}

func TestLaunchTerminalScope(t *testing.T) {
	t.Parallel()
	dir := terminalFixture(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "1 none"},
		{[]string{"--resume", "chat", "--remote", "server"}, "none none"},
		{[]string{"--resume", "chat"}, `none {"`},
	} {
		got := invoke(t, dir, rkitBinary, "", append([]string{"launch", "--agent", "claude"}, tc.args...)...)
		if got.code != 0 || !strings.HasPrefix(got.stdout, tc.want) {
			t.Errorf("%q: %+v", tc.args, got)
		}
	}
	testkit.Setenv(t, "RKIT_ROLE", "reviewer")
	got := invoke(t, dir, rkitBinary, "", "launch", "--agent", "claude", "--resume", "chat")
	if got.code != 0 || got.stdout != "1 none" {
		t.Fatal(got)
	}
}

func TestLaunchChecksLocalHooksOnly(t *testing.T) {
	t.Parallel()
	dir := terminalFixture(t)
	testkit.Setenv(t, "LAUNCH_ONLY", "1")
	testkit.Setenv(t, "FAIL_PROBE", "1")
	check := func(code int, calls string, args ...string) {
		t.Helper()
		got := invoke(t, dir, rkitBinary, "", args...)
		b, err := os.ReadFile(filepath.Join(dir, "calls"))
		if got.code != code || err != nil || string(b) != calls {
			t.Fatalf("%v: %+v, calls=%q err=%v", args, got, b, err)
		}
	}
	launch := []string{"launch", "--agent", "codex"}
	check(0, "launch\n", launch...)
	check(2, "launch\nprobe\n", "doctor")
	check(0, "launch\nprobe\nlaunch\n", launch...)
	testkit.Setenv(t, "FAIL_PROBE", "")
	const calls = "launch\nprobe\nlaunch\nprobe\n"
	check(0, calls, "doctor", "--model", "test")
	if _, err := os.Stat(filepath.Join(dir, "rkit/hooks-verified.json")); !os.IsNotExist(err) {
		t.Fatal("unexpected verification cache")
	}
	path := filepath.Join(dir, "config.toml")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"", string(original) + "enabled = false\n", strings.Replace(string(original), "sha256:", "invalid:", 1)} {
		if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		check(2, calls, launch...)
		if after, err := os.ReadFile(path); err != nil || string(after) != invalid {
			t.Fatal("launch changed hook approval")
		}
	}
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hooks.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	check(2, calls, launch...)
}

func TestLaunchWithConfigOverrideAndCommentedApproval(t *testing.T) {
	t.Parallel()
	dir := terminalFixture(t)
	testkit.Setenv(t, "LAUNCH_ONLY", "1")
	write := func(name, value string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	active := write("active.json", `{"orchestrator":"codex"}`)
	fallback := write("fallback.json", `{"orchestrator":"codex"}`)
	trust := writeHookFixture(t, dir, rkitBinary+" codex-hook "+fallback)
	trust = strings.ReplaceAll(trust, `"sha256:`, "'sha256:")
	trust = strings.ReplaceAll(trust, "\"\n", "' # approved\n")
	write("config.toml", trust+"enabled = true # active\n")
	if got := invoke(t, dir, rkitBinary, "", "--config", active); got.code != 0 {
		t.Fatal(got)
	}
	write("config.toml", trust+"enabled = false # disabled\n")
	if got := invoke(t, dir, rkitBinary, "", "--config", active); got.code != 2 {
		t.Fatal(got)
	}
}
