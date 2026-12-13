package hooks

import (
	"os"
	"path/filepath"
	"rkit/internal/core"
	"strings"
	"testing"
)

func TestRecordedEvents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	t.Setenv("RKIT_RUN_DIR", "")
	t.Setenv("RKIT_STATE_DIR", home)
	for _, name := range []string{"pre-bash-guard", "capture-failure", "capture-correction"} {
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
				if err := capture(name, event); err != nil {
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
	obj(event["tool_input"])["command"] = "printf RKIT_PROBE"
	for _, name := range required {
		if reason, err := recordProbe(dir, name, exe, event); reason != "" || err != nil {
			t.Fatalf("%s %v", reason, err)
		}
	}
	if _, err := verifyReceipts(dir, exe, true); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyReceipts(dir, "/other", true); err == nil {
		t.Fatal("accepted another executable")
	}
	event["session_id"] = "two"
	if _, err := recordProbe(dir, "Stop", exe, event); err != nil {
		t.Fatal(err)
	}
	if _, err := verifyReceipts(dir, exe, true); err == nil {
		t.Fatal("accepted unrelated session")
	}
}

func TestWorkerCommandNames(t *testing.T) {
	dir := realPath(t.TempDir())
	const url = "https://github.com/example/repo/pull/9"
	const exe = "/bin/rkit"
	if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(`{"trigger":{"pr_url":"`+url+`"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	event := func(cmd string) object {
		return object{"tool_name": "Bash", "tool_input": object{"command": exe + " " + cmd}}
	}
	for _, name := range []string{"pr", "pr-watch"} {
		for _, suffix := range []string{" watch " + url, " threads " + url + " --unreplied"} {
			if !ciAllowed(event(name+suffix), dir, exe) || ciAllowed(event(name+suffix+"0"), dir, exe) {
				t.Fatalf("unexpected permission for %s%s", name, suffix)
			}
		}
		if ciAllowed(event(name+" watch "+url+" --timeout 601"), dir, exe) || ciAllowed(event(name+" supervise "+url+" other"), dir, exe) {
			t.Fatal("unexpected watcher permission")
		}
	}
	for _, name := range []string{"inbox", "run-inbox"} {
		if !inboxCommand(event(name+" "+dir+" pull"), dir, exe) || inboxCommand(event(name+" "+dir+"/other pull"), dir, exe) {
			t.Fatalf("inbox scope changed for %s", name)
		}
	}
}

func TestEditKeepsEventRepository(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "other.txt")
	exe := filepath.Join(root, "echo-event")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n/bin/cat\n"), 0700); err != nil {
		t.Fatal(err)
	}
	s := step{handler: "post-edit-format", file: path}
	code, out, _, err := s.invoke(exe, root, nil, object{"cwd": root})
	v, e := core.DecodeJSON([]byte(out))
	if code != 0 || err != nil || e != nil || obj(v)["cwd"] != root || obj(obj(v)["tool_input"])["file_path"] != path {
		t.Fatal(code, out, err, e)
	}
}

func TestMissingEditOrigin(t *testing.T) {
	root := t.TempDir()
	exe := filepath.Join(root, "capture")
	file := filepath.Join(root, "saved")
	t.Setenv("EVENT_PATH", file)
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nif [ \"$1\" = post-edit-format ]; then /bin/cat > \"$EVENT_PATH\"; fi\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"relative.txt", filepath.Join(root, "absolute.txt")} {
		_, _, err := serial(exe, nil, object{"hook_event_name": "PostToolUse", "tool_name": "apply_patch", "tool_input": object{"command": "*** Update File: " + path}})
		event, e := core.Object(file)
		if err != nil || e != nil || str(event["cwd"]) != "" {
			t.Fatal(err, e, event)
		}
	}
}
