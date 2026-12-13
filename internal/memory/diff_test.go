package memory

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAdviceDiff(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(argv ...string) {
		t.Helper()
		if _, e := localGit(root, argv...); e != nil {
			t.Fatal(e)
		}
	}
	write := func(path, data string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(root, path), []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	git("init", "-q")
	p := project{root: root}
	check := func(path string, changed bool) {
		t.Helper()
		key := digest(path)
		got, err := p.changed(map[string][]string{key: {"hint"}})
		if err != nil || got[key] != changed || len(got) > 1 {
			t.Fatal(path, got, err)
		}
	}
	write("source", "one")
	write("unrelated", "one")
	write("windows", "original\n")
	write("automatic", "original\n")
	write("sparse", "not present")
	write(".gitattributes", "windows text eol=crlf\n")
	check("source", true)
	git("add", ".")
	git("-c", "user.name=Test", "-c", "user.email=t@example.org", "commit", "-qm", "base")
	check("source", false)
	write("windows", "original\r\n")
	check("windows", false)
	write("windows", "changed\r\n")
	check("windows", true)
	git("config", "core.autocrlf", "true")
	write("automatic", "original\r\n")
	check("automatic", false)
	git("config", "core.autocrlf", "false")
	check("automatic", true)
	git("update-index", "--skip-worktree", "sparse")
	if err := os.Remove(filepath.Join(root, "sparse")); err != nil {
		t.Fatal(err)
	}
	check("sparse", false)
	git("update-index", "--no-skip-worktree", "sparse")
	check("sparse", true)
	write("sparse", "staged")
	git("add", "sparse")
	git("update-index", "--skip-worktree", "sparse")
	if err := os.Remove(filepath.Join(root, "sparse")); err != nil {
		t.Fatal(err)
	}
	check("sparse", true)
	write("source", "two")
	check("source", true)
	git("add", "source")
	write("source", "one")
	check("source", true)
	git("restore", "--staged", "--", "source")
	check("source", false)
	if err := os.Chmod(filepath.Join(root, "source"), 0700); err != nil {
		t.Fatal(err)
	}
	check("source", true)
	git("config", "core.filemode", "false")
	check("source", false)
	write("source", "content change")
	check("source", true)
	write("source", "one")
	if err := os.Chmod(filepath.Join(root, "source"), 0600); err != nil {
		t.Fatal(err)
	}
	git("config", "filter.sentinel.clean", "touch called && cat")
	write(".gitattributes", "* filter=sentinel\n")
	write("unrelated", "changed")
	check("source", false)
	check("unrelated", true)
	if _, err := os.Stat(filepath.Join(root, "called")); !os.IsNotExist(err) {
		t.Fatal("clean filter ran")
	}
	if err := os.Remove(filepath.Join(root, "source")); err != nil {
		t.Fatal(err)
	}
	check("source", true)
}
func TestAdviceDiffRejectsLinkedParent(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "target"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	empty := gitEntry{"100644", "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391"}
	if empty.matches(root, "linked/target") {
		t.Fatal("followed linked parent")
	}
}
