package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRealPath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "project/src"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("project/src", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"/link/..":           "/project",
		"/link/missing/file": "/project/src/missing/file",
		"/missing":           "/missing",
	} {
		if got := RealPath(root + path); got != root+want {
			t.Errorf("%s: got %s, want %s", path, got, root+want)
		}
	}
}
