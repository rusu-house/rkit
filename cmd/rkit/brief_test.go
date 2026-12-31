package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"rkit/internal/testkit"
	"strings"
	"testing"
)

func TestSessionBrief(t *testing.T) {
	t.Parallel()
	root, state := repo(t), t.TempDir()
	testkit.Setenv(t, "RKIT_STATE_DIR", state)
	testkit.Setenv(t, "HERDR_ENV", "0")
	call := func(code int, args ...string) string {
		t.Helper()
		got := invoke(t, root, rkitBinary, "", append([]string{"session"}, args...)...)
		if got.code != code {
			t.Fatalf("%v: want %d, got %+v", args, code, got)
		}
		return strings.TrimSpace(got.stdout)
	}

	dir := call(0, "new", "round", "--why", "match invoice", "--constraint", "法人のみ", "--constraint", "offline",
		"--background", "100.5", "--suggestion", "touch unexpected", "--acceptance", "101", "--check", "true")
	before := call(0, "show", dir)
	brief := call(0, "brief", dir)
	var got map[string]any
	want := map[string]any{
		"objective": "round", "why": "match invoice", "constraints": []any{"法人のみ", "offline"},
		"background": []any{"100.5"}, "suggestions": []any{"touch unexpected"}, "acceptance_criteria": []any{"101"}, "checks": []any{"true"},
	}
	if json.Unmarshal([]byte(brief), &got) != nil || !reflect.DeepEqual(got, want) || before != call(0, "show", dir) {
		t.Fatal(brief)
	}
	checkCurrent := func(state string, ready bool) {
		t.Helper()
		var status, current map[string]any
		saved := call(0, "show", dir)
		out := call(0, "brief", dir, "--current")
		if json.Unmarshal([]byte(saved), &status) != nil || json.Unmarshal([]byte(out), &current) != nil {
			t.Fatal(saved, out)
		}
		expected := map[string]any{"task": want, "verification": map[string]any{
			"revision": status["revision"], "checks": map[string]any{"true": state}, "ready": ready,
		}}
		if !reflect.DeepEqual(current, expected) || saved != call(0, "show", dir) {
			t.Fatal(out)
		}
	}
	checkCurrent("pending", false)
	call(1, "verify", dir, "--", "touch", "unexpected")
	call(1, "done", dir, "not verified")
	call(0, "verify", dir, "--", "true")
	checkCurrent("passed", true)
	// An edit invalidates the result without changing the session revision.
	passed := call(0, "show", dir)
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	checkCurrent("stale", false)
	if passed != call(0, "show", dir) {
		t.Fatal("unexpected revision change")
	}
	call(1, "done", dir, "stale")
	call(0, "continue", dir, "--check", "true")
	checkCurrent("passed", true)
	call(0, "done", dir, "verified")
	if _, err := os.Stat(filepath.Join(root, "unexpected")); !os.IsNotExist(err) || brief != call(0, "brief", dir) {
		t.Fatal("suggestion executed or brief changed")
	}

	plain := call(0, "new", "simple")
	if out := call(0, "brief", plain); strings.Contains(out, "why") || !strings.Contains(out, "simple") {
		t.Fatal(out)
	}
	if out := call(0, "brief", plain, "--current"); out != `{"task":`+call(0, "brief", plain)+`}` {
		t.Fatal(out)
	}
	probe := call(0, "new", "read only", "--check", "touch unexpected")
	call(0, "brief", probe, "--current")
	call(2, "brief", probe, "--current", "--", "touch", "unexpected")
	if _, err := os.Stat(filepath.Join(root, "unexpected")); !os.IsNotExist(err) {
		t.Fatal("ran a registered command while reading the brief")
	}
	if err := os.WriteFile(filepath.Join(probe, "status.json"), []byte(`{"run_id":"other","revision":0}`), 0600); err != nil {
		t.Fatal(err)
	}
	if out := call(1, "brief", probe, "--current"); out != "" {
		t.Fatal("mixed two sessions", out)
	}
	// session init accepts an explicitly empty ID. It is distinct from a missing ID.
	legacy := filepath.Join(state, "empty-id")
	call(0, "init", legacy, "--run-id", "", "--kind", "manual", "--objective", "manual", "--cwd", root, "--check", "true")
	call(0, "verify", legacy, "--", "true")
	call(0, "verify", legacy)
	if out := call(0, "brief", legacy, "--current"); !strings.Contains(out, `"ready":true`) {
		t.Fatal(out)
	}
	if err := os.WriteFile(filepath.Join(legacy, "status.json"), []byte(`{"revision":0}`), 0600); err != nil {
		t.Fatal(err)
	}
	call(1, "brief", legacy, "--current")
	call(1, "new", "invalid", "--why", "one", "--why", "two")
	call(1, "new", "invalid", "--constraint", " ")
	call(1, "new", "invalid", "--background", "password=sample")
	call(1, "new", "invalid", "--suggestion", strings.Repeat("字", 1001))

	id := filepath.Join(state, "manual")
	args := []string{"init", id, "--run-id", "task", "--kind", "task", "--objective", "goal", "--cwd", root, "--why", "reason", "--constraint", "offline"}
	call(0, args...)
	call(3, args...)
	call(1, args[:len(args)-2]...)
	args[len(args)-1] = "online"
	call(1, args...)
	args[len(args)-1] = "offline"
	call(0, "checkpoint", id, "--state", "running", "--actor", "coordinator", "--summary", "work started")
	// Losing any one file must not turn an active session into a new one.
	saved := map[string]string{}
	for _, name := range []string{"status.json", "events.jsonl", "progress.md", "run.json"} {
		path := filepath.Join(id, name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		saved[path] = string(data)
	}
	for path := range saved {
		if err := os.Rename(path, path+".saved"); err != nil {
			t.Fatal(err)
		}
		call(1, args...)
		args[len(args)-1] = "online"
		call(1, args...)
		args[len(args)-1] = "offline"
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("recreated %s", path)
		}
		if err := os.Rename(path+".saved", path); err != nil {
			t.Fatal(err)
		}
		for file, want := range saved {
			if data, err := os.ReadFile(file); err != nil || string(data) != want {
				t.Fatalf("missing %s changed %s: %v", path, file, err)
			}
		}
	}
	if out := call(0, "brief", id); !strings.Contains(out, "offline") || strings.Contains(out, "online") {
		t.Fatal(out)
	}
}
