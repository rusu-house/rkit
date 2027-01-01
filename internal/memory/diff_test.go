package memory

import (
	"os"
	"path/filepath"
	"rkit/internal/core"
	"strings"
	"testing"
)

func TestAdviceDiff(t *testing.T) {
	root := memoryHome(t) + "/repo"
	emptyRepo(t, root)
	p := project{root: root}
	check := func(path string, changed bool) {
		t.Helper()
		key := core.Digest(path)
		got, err := p.changed(map[string][]string{key: {"hint"}})
		if err != nil || got[key] != changed || len(got) > 1 {
			t.Fatal(path, got, err)
		}
	}
	write(t, root+"/source", "one")
	write(t, root+"/unrelated", "one")
	// Split CR and LF across the read buffer, and retain the final unterminated line.
	prefix := strings.Repeat("x", 4095)
	write(t, root+"/windows", prefix+"\noriginal")
	write(t, root+"/automatic", "original\n")
	write(t, root+"/sparse", "not present")
	write(t, root+"/.gitattributes", "windows text eol=crlf\n")
	check("source", true)
	commitAll(t, root)
	check("source", false)
	write(t, root+"/windows", prefix+"\r\noriginal")
	check("windows", false)
	write(t, root+"/windows", prefix+"\r\nchanged")
	check("windows", true)
	git(t, root, "config", "core.autocrlf", "true")
	write(t, root+"/automatic", "original\r\n")
	check("automatic", false)
	git(t, root, "config", "core.autocrlf", "false")
	check("automatic", true)
	git(t, root, "update-index", "--skip-worktree", "sparse")
	if err := os.Remove(filepath.Join(root, "sparse")); err != nil {
		t.Fatal(err)
	}
	check("sparse", false)
	git(t, root, "update-index", "--no-skip-worktree", "sparse")
	check("sparse", true)
	write(t, root+"/sparse", "staged")
	git(t, root, "add", "sparse")
	git(t, root, "update-index", "--skip-worktree", "sparse")
	if err := os.Remove(filepath.Join(root, "sparse")); err != nil {
		t.Fatal(err)
	}
	check("sparse", true)
	write(t, root+"/source", "two")
	check("source", true)
	git(t, root, "add", "source")
	write(t, root+"/source", "one")
	check("source", true)
	git(t, root, "restore", "--staged", "--", "source")
	check("source", false)
	if err := os.Chmod(filepath.Join(root, "source"), 0700); err != nil {
		t.Fatal(err)
	}
	check("source", true)
	git(t, root, "config", "core.filemode", "false")
	check("source", false)
	write(t, root+"/source", "content change")
	check("source", true)
	write(t, root+"/source", "one")
	if err := os.Chmod(filepath.Join(root, "source"), 0600); err != nil {
		t.Fatal(err)
	}
	git(t, root, "config", "filter.sentinel.clean", "touch called && cat")
	write(t, root+"/.gitattributes", "* filter=sentinel\n")
	write(t, root+"/unrelated", "changed")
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

func TestEffectiveConversions(t *testing.T) {
	root := memoryHome(t) + "/repo"
	emptyRepo(t, root)
	write(t, root+"/source", "one\n")
	write(t, root+"/binary", "\x01\x02\x03\x04\n")
	write(t, root+"/raw", "one\n")
	write(t, root+"/.gitattributes", "binary text=auto\nraw -crlf\n")
	commitAll(t, root)
	p := project{root: root}
	git(t, root, "config", "core.eol", "crlf")
	for _, attr := range []string{"crlf=auto", "text=auto"} {
		write(t, root+"/.gitattributes", "source "+attr+"\nbinary "+attr+" eol=lf\n")
		write(t, root+"/binary", "\x01\x02\x03\x04\r\n")
		for _, content := range []string{"one\r\n", "two\r\n"} {
			write(t, root+"/source", content)
			got, e := p.changed(map[string][]string{core.Digest("source"): {"a"}, core.Digest("binary"): {"a"}})
			if e != nil || got[core.Digest("source")] != (content == "two\r\n") || !got[core.Digest("binary")] {
				t.Fatal(attr, got, e)
			}
		}
	}
	write(t, root+"/.gitattributes", "binary text=auto\nraw -crlf\n")
	for _, setting := range []string{"true", "True", "1", "yes"} {
		git(t, root, "config", "--global", "core.autocrlf", setting)
		write(t, root+"/source", "one\r\n")
		write(t, root+"/binary", "\x01\x02\x03\x04\r\n")
		write(t, root+"/raw", "one\r\n")
		want := map[string][]string{core.Digest("source"): {"a"}, core.Digest("raw"): {"a"}, core.Digest("binary"): {"a"}}
		got, e := p.changed(want)
		if e != nil || got[core.Digest("source")] || !got[core.Digest("raw")] || !got[core.Digest("binary")] {
			t.Fatal(setting, got, e)
		}
		write(t, root+"/source", "two\r\n")
		got, e = p.changed(want)
		if e != nil || !got[core.Digest("source")] {
			t.Fatal(e, got)
		}
	}
}
