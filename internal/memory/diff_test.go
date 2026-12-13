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
		got, err := p.changed(map[string]bool{key: true})
		if err != nil || got[key] != changed || len(got) > 1 {
			t.Fatal(path, got, err)
		}
	}
	write("source", "one")
	write("unrelated", "one")
	check("source", true)
	git("add", ".")
	git("-c", "user.name=Test", "-c", "user.email=t@example.org", "commit", "-qm", "base")
	check("source", false)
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
