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
	call(1, "verify", dir, "--", "touch", "unexpected")
	call(1, "done", dir, "not verified")
	call(0, "verify", dir, "--", "true")
	call(0, "done", dir, "verified")
	if _, err := os.Stat(filepath.Join(root, "unexpected")); !os.IsNotExist(err) || brief != call(0, "brief", dir) {
		t.Fatal("suggestion executed or brief changed")
	}

	plain := call(0, "new", "simple")
	if out := call(0, "brief", plain); strings.Contains(out, "why") || !strings.Contains(out, "simple") {
		t.Fatal(out)
	}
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
