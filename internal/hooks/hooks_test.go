package hooks

import (
	"os"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/testkit"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	testkit.Isolate()
	os.Exit(m.Run())
}

func TestRecordedEvents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	t.Setenv("RKIT_RUN_DIR", "")
	t.Setenv("RKIT_STATE_DIR", home)
	t.Setenv("RKIT_BASH_GUARD", "on")
	for _, name := range []string{"pre-bash-guard", "capture-failure"} {
		files, err := filepath.Glob(filepath.Join("../../tests/fixtures", name, "*.json"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s fixtures: %v", name, err)
		}
		for _, file := range files {
			base := filepath.Base(file)
			t.Run(base, func(t *testing.T) {
				event, err := core.Object(file)
				if err != nil {
					t.Fatal(err)
				}
				if name == "pre-bash-guard" {
					blocked := guard(event, nil) == 2
					if blocked != strings.HasPrefix(base, "block-") {
						t.Fatalf("blocked=%v", blocked)
					}
					return
				}
				dir := t.TempDir()
				t.Setenv("CLAUDE_HOME", dir)
				if err := capture(event); err != nil {
					t.Fatal(err)
				}
				events, err := rows(filepath.Join(dir, "learnings/signals.jsonl"))
				if err != nil {
					t.Fatal(err)
				}
				if (len(events) == 1) != strings.HasPrefix(base, "capture-") {
					t.Fatalf("captured %d", len(events))
				}
			})
		}
	}
}

func TestSandboxedDeleteRequiresConfinement(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("RKIT_STATE_DIR", dir)
	t.Setenv("RKIT_RUN_DIR", dir)
	t.Setenv("RKIT_BASH_GUARD", "on")
	input := object{"command": "rm generated.txt"}
	event := object{"tool_input": input}
	settings := object{"enabled": true, "allowUnsandboxedCommands": false, "failIfUnavailable": true}
	for _, key := range []string{"enabled", "allowUnsandboxedCommands", "failIfUnavailable", ""} {
		if key != "" {
			settings[key] = !settings[key].(bool)
		}
		if err := core.AtomicJSON(filepath.Join(dir, ".role-settings.json"), object{"sandbox": settings}); err != nil {
			t.Fatal(err)
		}
		if (guard(event, nil) == 0) != (key == "") {
			t.Errorf("unexpected verdict with %s toggled", key)
		}
		if key != "" {
			settings[key] = !settings[key].(bool)
		}
	}
	input["dangerouslyDisableSandbox"] = true
	if guard(event, nil) != 2 {
		t.Fatal("allowed an unsandboxed delete")
	}
}
func TestProbeReceipts(t *testing.T) {
	dir := t.TempDir()
	const exe = "/installed/rkit"
	event := object{"session_id": "one", "tool_name": "exec_command", "tool_input": object{"cmd": "printf RKIT_PROBE; ls"}}
	if err := normalize(event); err != nil {
		t.Fatal(err)
	}
	if reason, err := recordProbe(dir, "PreToolUse", exe, event); reason == "" || err != nil {
		t.Fatal("probe accepted unrelated commands")
	}
	if entries, _ := os.ReadDir(dir); len(entries) > 0 {
		t.Fatal("recorded refused event")
	}
	core.Obj(event["tool_input"])["command"] = "printf RKIT_PROBE"
	for _, name := range []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse"} {
		if reason, err := recordProbe(dir, name, exe, event); reason != "" || err != nil {
			t.Fatalf("%s %v", reason, err)
		}
	}
	if err := verifyReceipts(dir, exe, true); err == nil || !strings.Contains(err.Error(), "Stop") {
		t.Fatalf("missing Stop event went unreported: %v", err)
	}
	if _, err := recordProbe(dir, "Stop", exe, event); err != nil {
		t.Fatal(err)
	}
	if err := verifyReceipts(dir, exe, false); err == nil || !strings.Contains(err.Error(), "CLI exit") {
		t.Fatalf("ignored unsuccessful agent exit: %v", err)
	}
	if err := verifyReceipts(dir, exe, true); err != nil {
		t.Fatal(err)
	}
	if err := verifyReceipts(dir, "/other", true); err == nil {
		t.Fatal("accepted another executable")
	}
	event["session_id"] = "two"
	if _, err := recordProbe(dir, "Stop", exe, event); err != nil {
		t.Fatal(err)
	}
	if err := verifyReceipts(dir, exe, true); err == nil {
		t.Fatal("accepted unrelated session")
	}
}

func TestWorkerCommandNames(t *testing.T) {
	dir := core.RealPath(t.TempDir())
	const url = "https://github.com/example/repo/pull/9"
	const exe = "/bin/rkit"
	if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(`{"trigger":{"pr_url":"`+url+`"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	event := func(cmd string) object {
		return object{"tool_name": "Bash", "tool_input": object{"command": exe + " " + cmd}}
	}
	logs := "gh run view 12 --log-failed --repo example/repo"
	allowed := func(cmd string) bool {
		return ciAllowed(object{"tool_name": "Bash", "tool_input": object{"command": cmd}}, dir)
	}
	if !allowed(logs) || allowed(logs+"0") || allowed(exe+" pr watch "+url) || allowed(exe+" pr threads "+url+" --unreplied") {
		t.Fatal("unexpected CI manager permission")
	}
	if !inboxCommand(event("inbox "+dir+" pull"), dir, exe) || inboxCommand(event("inbox "+dir+"/other pull"), dir, exe) {
		t.Fatal("inbox scope changed")
	}
}

func TestPythonFailureKind(t *testing.T) {
	for command, want := range map[string]string{
		"python -m unittest":            "test",
		"python3 -m pytest":             "test",
		"python3 test_retry.py":         "test",
		"python -c'import foo.test.py'": "",
		"python -test.py":               "",
		"python3 --spec.js":             "",
	} {
		if got, _ := failure(command, "Traceback: ModuleNotFoundError"); got != want {
			t.Errorf("%s: got %q, want %q", command, got, want)
		}
	}
}
