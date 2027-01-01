package memory

import (
	"os"
	"path/filepath"
	"rkit/internal/testkit"
	"testing"
)

func TestMain(m *testing.M) {
	testkit.Isolate()
	os.Exit(m.Run())
}

func memoryHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", home+"/.gitconfig")
	t.Setenv("RKIT_STATE_DIR", home+"/state")
	t.Setenv("CODEX_HOME", home+"/codex")
	t.Setenv("CLAUDE_HOME", home+"/claude")
	t.Setenv("PI_CODING_AGENT_DIR", home+"/pi")
	return home
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, root string, argv ...string) {
	t.Helper()
	if _, err := localGit(root, argv...); err != nil {
		t.Fatalf("git %v: %v", argv, err)
	}
}

func commitAll(t *testing.T, root string) {
	t.Helper()
	git(t, root, "add", ".")
	git(t, root, "-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "base")
}

func emptyRepo(t *testing.T, root string) {
	t.Helper()
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	git(t, root, "init", "-q", "--template=")
}

func initRepo(t *testing.T, root string) {
	t.Helper()
	emptyRepo(t, root)
	write(t, root+"/source", "old")
	commitAll(t, root)
}

func chdir(t *testing.T, path string) {
	t.Helper()
	prev, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(prev); err != nil {
			t.Error(err)
		}
	})
}
