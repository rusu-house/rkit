package main

import (
	"os"
	"path/filepath"
	"rkit/internal/args"
	"rkit/internal/testkit"
	"slices"
	"strings"
	"testing"
)

// Exercise the installed CLI surface without a project, agent, config or network.
func TestPublicHelp(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	testkit.Setenv(t, "PATH", root)
	testkit.Setenv(t, "RKIT_ROOT", filepath.Join(root, "missing"))
	testkit.Setenv(t, "RKIT_CONFIG", filepath.Join(root, "missing.json"))
	testkit.Setenv(t, "RKIT_STATE_DIR", filepath.Join(root, "state"))
	read := func(path string) string {
		t.Helper()
		argv := strings.Fields(path)
		long := invoke(t, root, rkitBinary, "", append(argv, "--help")...)
		short := invoke(t, root, rkitBinary, "", append(argv, "-h")...)
		if long != short || long.code != 0 || long.stderr != "" || !strings.Contains(long.stdout, "Usage: rkit ") {
			t.Fatalf("%s: long=%+v short=%+v", path, long, short)
		}
		return long.stdout
	}
	top := read("")
	count := 0
	var check func(string, args.Topic)
	check = func(path string, topic args.Topic) {
		t.Helper()
		count++
		out := read(path)
		if topic.Summary == "" || !strings.Contains(out, topic.Summary) || !strings.Contains(out, "Example:\n  ") || !strings.Contains(topic.Example, "rkit ") {
			t.Errorf("%s: expected its own summary and example, got %s", path, out)
		}
		synopsis, _, _ := strings.Cut(out, "\n")
		for _, k := range strings.Fields(topic.Required) {
			if !slices.Contains(strings.Fields(topic.Values), k) || !slices.Contains(strings.Fields(synopsis), k) {
				t.Errorf("%s: missing required flag %s", path, k)
			}
		}
		for _, k := range strings.Fields(topic.Values + " " + topic.Switches) {
			if !slices.Contains(strings.Fields(out), k) {
				t.Errorf("%s: missing flag %s", path, k)
			}
		}
		seen := map[string]bool{}
		for _, child := range topic.Children {
			if seen[child.Name] || !strings.Contains(out, "\n  "+child.Name+" ") || !strings.Contains(out, child.Summary) {
				t.Errorf("%s: missing or duplicate action %s", path, child.Name)
			}
			seen[child.Name] = true
			check(path+" "+child.Name, child)
		}
	}
	for _, c := range commands {
		listed := strings.Contains(top, "\n  "+c.name+" ")
		if listed != (c.topic != nil) {
			t.Errorf("incorrect visibility for %s", c.name)
		}
		if c.topic != nil {
			check(c.name, *c.topic)
		}
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("help changed the working directory: %v %v", entries, err)
	}
	t.Logf("verified both help flags for %d public command paths", count)
}

func TestHelpPaths(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, tc := range []struct{ path, contains string }{
		{"worker start", "DIR --role ROLE"},
		{"worker start", "investigator"},
		{"worker start", "rkit session new"},
		{"worker start", "rkit worker wait"},
		{"worker resolve", "Profiles:"},
		{"inbox some-dir --side coordinator send", "--kind KIND --key KEY --body TEXT"},
		{"inbox --side=worker some-dir ack", "--message ID --token TOKEN"},
		{"layout session bind", "rkit layout session bind ID"},
		{"session restore", "restart eligible PR monitors"},
		{"pr threads", "--unreplied"},
		{"advisor ask", "--question-file FILE"},
		{"launch", "[options] [-- AGENT_ARGS...]"},
		{"--dry-run", "rkit worker --help"},
	} {
		got := invoke(t, root, rkitBinary, "", strings.Fields(tc.path+" --help")...)
		if got.code != 0 || !strings.Contains(got.stdout, tc.contains) {
			t.Errorf("%s: want %q in %+v", tc.path, tc.contains, got)
		}
	}
	for _, path := range []string{"launch --dry-run -- --help", "--dry-run -- -h", "resume chat-id --dry-run -- --help"} {
		got := invoke(t, root, rkitBinary, "", strings.Fields(path)...)
		if got.code != 0 || strings.Contains(got.stdout, "Usage:") || !strings.Contains(got.stdout, "-h") {
			t.Errorf("%s: agent help was not forwarded: %+v", path, got)
		}
	}
}
