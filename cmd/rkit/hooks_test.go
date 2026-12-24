package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/testkit"
	"sort"
	"strings"
	"testing"
	"time"
)

type pluginHook struct {
	event, matcher, command string
	timeout                 time.Duration
}

func pluginHooks(t *testing.T) []pluginHook {
	t.Helper()
	data, err := os.ReadFile("../../claude/hooks/hooks.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []struct {
				Command string
				Timeout int
			}
		}
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	var hooks []pluginHook
	for event, groups := range manifest.Hooks {
		for _, group := range groups {
			for _, h := range group.Hooks {
				timeout := 60 * time.Second
				if h.Timeout > 0 {
					timeout = time.Duration(h.Timeout) * time.Second
				}
				hooks = append(hooks, pluginHook{event, group.Matcher, h.Command, timeout})
			}
		}
	}
	sort.SliceStable(hooks, func(i, j int) bool { return hooks[i].event+hooks[i].matcher < hooks[j].event+hooks[j].matcher })
	return hooks
}

func onlyHook(t *testing.T, event, matcher, name string) pluginHook {
	t.Helper()
	var found []pluginHook
	for _, h := range pluginHooks(t) {
		if h.event == event && h.matcher == matcher && strings.HasSuffix(h.command, " "+name) {
			found = append(found, h)
		}
	}
	if len(found) != 1 {
		t.Fatalf("want one %s hook for %s %q, got %d", name, event, matcher, len(found))
	}
	return found[0]
}

func installed(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	bin := filepath.Join(home, ".local/bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(rkitBinary, filepath.Join(bin, "rkit")); err != nil {
		t.Fatal(err)
	}
	return home
}

func sampleEvent(event, matcher, dir string) map[string]any {
	e := map[string]any{"session_id": "e2e", "transcript_path": filepath.Join(dir, ".transcript.jsonl"), "cwd": dir, "hook_event_name": event, "permission_mode": "default"}
	tool, _, _ := strings.Cut(matcher, "|")
	response := map[string]any{"stdout": "", "stderr": "", "interrupted": false}
	switch tool {
	case "Bash":
		e["tool_input"] = map[string]any{"command": "git status", "description": "Show status"}
	case "Edit":
		file := filepath.Join(dir, "notes.txt")
		e["tool_input"] = map[string]any{"file_path": file, "old_string": "a", "new_string": "b"}
		response = map[string]any{"filePath": file, "success": true}
	case "AskUserQuestion":
		option := func(label string) map[string]any { return map[string]any{"label": label, "description": label} }
		e["tool_input"] = map[string]any{"questions": []any{map[string]any{"question": "Proceed?", "header": "Plan", "multiSelect": false, "options": []any{option("Yes"), option("No")}}}}
	}
	if tool != "" {
		e["tool_name"], e["tool_use_id"] = tool, "toolu_e2e"
	}
	switch event {
	case "PostToolUse":
		e["tool_response"] = response
	case "PostToolUseFailure":
		e["error"] = "Exit code 1"
	case "PreCompact", "PostCompact":
		e["trigger"] = "manual"
	case "SessionStart":
		e["source"] = "startup"
	case "SessionEnd":
		e["reason"] = "other"
	case "Stop":
		e["stop_hook_active"] = false
	case "UserPromptSubmit":
		e["prompt"] = "Summarize the notes"
	}
	return e
}

func runHook(t *testing.T, home, dir string, h pluginHook, event map[string]any, env ...string) result {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), h.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", h.command)
	cmd.Dir = dir
	cmd.Env = append([]string{"HOME=" + home, "PATH=" + testkit.GitDir + ":/usr/bin:/bin", "TMPDIR=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "CLAUDE_PROJECT_DIR=" + dir, "CLAUDE_PLUGIN_ROOT=" + root}, env...)
	cmd.Stdin = bytes.NewReader(payload)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatalf("%s exceeded its %s timeout", h.command, h.timeout)
	}
	return result{stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()}
}

func TestPluginHooksRunInstalledBinary(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	home := installed(t)
	hooks := pluginHooks(t)
	if len(hooks) == 0 {
		t.Fatal("hooks.json defines no hooks")
	}
	for _, h := range hooks {
		name := h.event + "/" + h.matcher + "/" + strings.TrimPrefix(h.command, `"$HOME/.local/bin/rkit" `)
		t.Run(name, func(t *testing.T) {
			got := runHook(t, home, dir, h, sampleEvent(h.event, h.matcher, dir))
			if got.code != 0 {
				t.Fatalf("exit %d: %s", got.code, got.stderr)
			}
			if out := strings.TrimSpace(got.stdout); out != "" && !json.Valid([]byte(out)) {
				t.Fatalf("stdout is not JSON: %q", out)
			}
		})
	}
}

func TestPluginGuardBlocksRecordedCommands(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	home := installed(t)
	var chain []pluginHook
	for _, h := range pluginHooks(t) {
		if h.event == "PreToolUse" && h.matcher == "Bash" {
			chain = append(chain, h)
		}
	}
	files, err := filepath.Glob("../../tests/fixtures/pre-bash-guard/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("fixtures: %v", err)
	}
	for _, file := range files {
		base := filepath.Base(file)
		t.Run(base, func(t *testing.T) {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var fixture map[string]any
			if err := json.Unmarshal(data, &fixture); err != nil {
				t.Fatal(err)
			}
			blocked := false
			for _, h := range chain {
				event := sampleEvent(h.event, h.matcher, dir)
				event["tool_input"] = fixture["tool_input"]
				got := runHook(t, home, dir, h, event, "RKIT_BASH_GUARD=on")
				if got.code == 2 && strings.TrimSpace(got.stderr) != "" {
					blocked = true
				} else if got.code != 0 {
					t.Fatalf("%s exit %d: %s", h.command, got.code, got.stderr)
				}
			}
			if blocked != strings.HasPrefix(base, "block-") {
				t.Fatalf("blocked=%v", blocked)
			}
		})
	}
}

func TestPluginStopHoldsCoordinatorWithPendingRun(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	home := installed(t)
	event := sampleEvent("Stop", "", dir)
	pending := filepath.Join(home, ".local/state/rkit/runs/project/pending")
	worker, err := json.Marshal(map[string]any{"name": "w", "assignment_id": "a", "coordinator_session": event["session_id"]})
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"session", "init", pending, "--run-id", "pending", "--kind", "test", "--objective", "verify", "--cwd", dir},
		{"session", "update", pending, "--state", "running", "--actor", "hook", "--summary", "started", "--expected-revision", "0", "--increment-attempt", "--worker-json", string(worker)},
	} {
		cmd := exec.Command(filepath.Join(home, ".local/bin/rkit"), args...)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	stop := onlyHook(t, "Stop", "", "stop-run-guard")
	if got := runHook(t, home, dir, stop, event); got.code != 2 || !strings.Contains(got.stderr, "Workers pending") {
		t.Fatalf("%+v", got)
	}
	if got := runHook(t, home, dir, stop, event); got.code != 0 {
		t.Fatalf("second stop: %+v", got)
	}
}

func TestCoordinatorStopChecks(t *testing.T) {
	for _, handler := range []string{"codex-hook", "stop-run-guard"} {
		t.Run(handler, func(t *testing.T) {
			t.Parallel()
			dir := repo(t)
			event, err := json.Marshal(sampleEvent("Stop", "", dir))
			if err != nil {
				t.Fatal(err)
			}
			state := t.TempDir()
			testkit.Setenv(t, "RKIT_STATE_DIR", state)
			testkit.Setenv(t, "COUNTER", filepath.Join(state, "counter"))
			if err := os.Mkdir(filepath.Join(dir, ".rkit"), 0700); err != nil {
				t.Fatal(err)
			}
			write := func(name, text string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(".rkit/verification.json", `{"mode":"enforce","checks":["true","sh check PRIVATE_ARG"],"inputs":["check"]}`)
			write("check", "echo run >> \"$COUNTER\"\ngrep -q fixed source && exit 0\ncat diagnostic\necho 'password=example-only'\necho 'wrong result' >&2\nexit 7\n")
			for _, args := range [][]string{{"add", "."}, {"-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "checks"}, {"update-ref", "refs/remotes/origin/main", "HEAD"}} {
				if _, err := git(dir, args...); err != nil {
					t.Fatal(err)
				}
			}
			stop := func(code int) string {
				t.Helper()
				got := invoke(t, dir, rkitBinary, string(event), handler)
				if got.code != code {
					t.Fatalf("expected %d, got %+v", code, got)
				}
				return got.stderr
			}
			write("source", "broken")
			write("diagnostic", "password:\nvalue-only\n"+strings.Repeat("line\n", 57))
			stop(0) // shadow by default
			testkit.Setenv(t, "RKIT_STOP_CHECKS", "on")
			testkit.Setenv(t, "RKIT_ROLE", "implementer")
			stop(0) // a native worker has no run directory
			testkit.Setenv(t, "RKIT_ROLE", "")
			// None of the original command arguments, stdout or stderr may
			// appear in the hook response, including across chunk boundaries.
			failure := func() {
				t.Helper()
				msg := stop(2)
				if !strings.Contains(msg, "exit 7") || !strings.Contains(msg, "check 2 of 2") || !strings.Contains(msg, "Rerun") {
					t.Fatalf("missing diagnosis: %s", msg)
				}
				for _, raw := range []string{"PRIVATE_ARG", "example-only", "value-only", "wrong result", "HIDDEN", "Unexpected token", "EXPECTED_DIAGNOSTIC"} {
					if strings.Contains(msg, raw) {
						t.Fatalf("forwarded command or output to agent: %s", msg)
					}
				}
			}
			failure()
			write("source", "fixed")
			stop(0)
			stop(0)
			write("source", "regression")
			for _, text := range []string{
				"{'password': b'HIDDEN'}\n{'password': 'part ' \n 'value-only'}\npassword: 'part '' HIDDEN'\n",
				strings.Repeat("Unexpected token\n", 5000) + "EXPECTED_DIAGNOSTIC\n",
				"password=\"" + strings.Repeat("x", 65536) + "\nvalue-only\"\n",
			} {
				write("diagnostic", text)
				failure()
			}
			if data, err := os.ReadFile(filepath.Join(state, "counter")); err != nil || string(data) != "run\nrun\nrun\nrun\nrun\n" {
				t.Fatalf("unexpected invocations: %s (%v)", data, err)
			}
		})
	}
}
