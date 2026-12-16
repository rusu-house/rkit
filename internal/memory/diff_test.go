package memory

import (
	"os"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/testkit"
	"testing"
)

func TestMain(m *testing.M) {
	testkit.Isolate()
	os.Exit(m.Run())
}

func isolateGitSettings(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "config"))
}

func TestAdviceDiff(t *testing.T) {
	isolateGitSettings(t)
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
		key := core.Digest(path)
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

func TestEffectiveConversions(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	isolateGitSettings(t)
	git := func(args ...string) {
		if _, err := localGit(root, args...); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, data string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write("source", "one\n")
	write("binary", "\x01\x02\x03\x04\n")
	write("raw", "one\n")
	write(".gitattributes", "binary text=auto\nraw -crlf\n")
	git("add", ".")
	git("-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "initial")
	p := project{root: root}
	git("config", "core.eol", "crlf")
	for _, attr := range []string{"crlf=auto", "text=auto"} {
		write(".gitattributes", "source "+attr+"\nbinary "+attr+" eol=lf\n")
		write("binary", "\x01\x02\x03\x04\r\n")
		for _, content := range []string{"one\r\n", "two\r\n"} {
			write("source", content)
			got, e := p.changed(map[string][]string{core.Digest("source"): {"a"}, core.Digest("binary"): {"a"}})
			if e != nil || got[core.Digest("source")] != (content == "two\r\n") || !got[core.Digest("binary")] {
				t.Fatal(attr, got, e)
			}
		}
	}
	write(".gitattributes", "binary text=auto\nraw -crlf\n")
	for _, setting := range []string{"true", "True", "1", "yes"} {
		git("config", "--global", "core.autocrlf", setting)
		write("source", "one\r\n")
		write("binary", "\x01\x02\x03\x04\r\n")
		write("raw", "one\r\n")
		want := map[string][]string{core.Digest("source"): {"a"}, core.Digest("raw"): {"a"}, core.Digest("binary"): {"a"}}
		got, e := p.changed(want)
		if e != nil || got[core.Digest("source")] || !got[core.Digest("raw")] || !got[core.Digest("binary")] {
			t.Fatal(setting, got, e)
		}
		write("source", "two\r\n")
		got, e = p.changed(want)
		if e != nil || !got[core.Digest("source")] {
			t.Fatal(e, got)
		}
	}
}
