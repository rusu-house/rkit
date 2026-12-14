package hooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func guardHome(t *testing.T) string {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("RKIT_CONFIG", "")
	t.Setenv("RKIT_RUN_DIR", "")
	t.Setenv("RKIT_STATE_DIR", home)
	t.Setenv("RKIT_BASH_GUARD", "")
	return home
}

func TestGuardAllowsRestoringNamedFiles(t *testing.T) {
	guardHome(t)
	dir := t.TempDir()
	for _, name := range []string{"a.go", "b.go", "src/c.go"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cases := map[string]int{
		"git restore a.go":                               0,
		"git restore a.go src/c.go":                      0,
		"git checkout -- a.go":                           0,
		"git checkout HEAD -- b.go":                      0,
		"git restore --source HEAD~1 a.go":               0,
		"git restore src":                                2,
		"git restore .":                                  2,
		"git restore --staged -W .":                      2,
		"git restore --pathspec-from-file a.go":          2,
		"git restore --pathspec-from-file=a.go":          2,
		"git checkout --pathspec-from-file a.go -- b.go": 2,
		"git restore -SW .":                              2,
		"git restore 'a*'":                               2,
		"git restore a.go missing.go":                    2,
		"git checkout -- .":                              2,
		"git -C other restore a.go":                      2,
		"git --work-tree=/tmp restore a.go":              2,
		"git restore a.go && git restore src":            2,
		"git checkout --\t.":                             2,
		"git checkout HEAD --\t.":                        2,
		"echo . | xargs git checkout -- a.go":            2,
		"git ls-files | xargs git restore a.go":          2,
		"cd /other && git checkout -- a.go":              2,
		"GIT_WORK_TREE=/x git restore a.go":              2,
		"git -c core.worktree=/x restore a.go":           2,
		"git restore $(cat list)":                        2,
	}
	for cmd, want := range cases {
		event := object{"cwd": dir, "tool_input": object{"command": cmd}}
		if got := guard(event, nil); got != want {
			t.Errorf("%s: got %d, want %d", cmd, got, want)
		}
	}
}

func TestGuardReleasesAfterRepeatedBlocks(t *testing.T) {
	guardHome(t)
	dir := t.TempDir()
	event := func(session, cmd string) object {
		return object{"cwd": dir, "session_id": session, "tool_input": object{"command": cmd}}
	}
	for i, want := range []int{2, 2, 0, 0} {
		if got := guard(event("one", "rm tmp_run1.json"), nil); got != want {
			t.Fatalf("attempt %d: got %d, want %d", i+1, got, want)
		}
	}
	if guard(event("two", "rm tmp_run1.json"), nil) != 2 {
		t.Fatal("released another session")
	}
	if guard(event("one", "rm other.json"), nil) != 2 {
		t.Fatal("released a different command under the same rule")
	}
	if guard(event("one", "git restore ."), nil) != 2 {
		t.Fatal("released another rule")
	}
	for range 3 {
		if guard(event("", "rm tmp_run1.json"), nil) != 2 {
			t.Fatal("released without a session")
		}
	}
	for range 3 {
		if guard(event("one", "rm -rf /"), nil) != 2 {
			t.Fatal("released a hard limit")
		}
	}
}

func TestGuardShadowRecordsWithoutBlocking(t *testing.T) {
	home := guardHome(t)
	t.Setenv("RKIT_BASH_GUARD", "shadow")
	event := object{"cwd": t.TempDir(), "tool_input": object{"command": "rm tmp_run1.json"}}
	if guard(event, nil) != 0 {
		t.Fatal("shadow blocked a delete")
	}
	data, err := os.ReadFile(filepath.Join(home, "events.jsonl"))
	if err != nil || !strings.Contains(string(data), `"shadow"`) {
		t.Fatalf("shadow did not record: %v", err)
	}
	if guard(object{"tool_input": object{"command": "rm -rf /"}}, nil) != 2 {
		t.Fatal("shadow relaxed a hard limit")
	}
}
