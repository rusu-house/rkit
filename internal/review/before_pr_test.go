package review

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"rkit/internal/core"
	"strings"
	"testing"
)

func TestBeforePR(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("RKIT_STATE_DIR", t.TempDir())
	t.Setenv("RKIT_ROOT", root)
	t.Setenv("RKIT_CONFIG", filepath.Join(root, "examples/codex.json"))
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		identity := []string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}
		if out, err := exec.Command("git", append(identity, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	commit := func(file string) string {
		t.Helper()
		write(t, filepath.Join(dir, file), file+"\n")
		run("add", file)
		run("commit", "-q", "-m", file)
		return core.Git(dir, "rev-parse", "HEAD")
	}
	target := ""
	check := func(want string) {
		t.Helper()
		err := BeforePR(dir, target)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Fatalf("want %q, got %v", want, err)
		}
	}
	run("init", "-q", "-b", "main")
	remote := t.TempDir()
	run("init", "-q", "--bare", remote)
	run("remote", "add", "origin", remote)
	run("config", "remote.origin.pushurl", "https://github.com/example/demo.git")
	base := commit("base.go")
	run("update-ref", "refs/remotes/origin/main", base)
	run("switch", "-q", "-c", "docs")
	commit("README.md")
	check("")
	// The release branch lacks base.go, so this PR would add code to it.
	run("update-ref", "refs/remotes/origin/release", core.Git(dir, "commit-tree", "-m", "empty", "4b825dc642cb6eb9a060e54bf8d69288fbee4904"))
	target = "release"
	check("--base origin/release")
	target = "gone"
	check("origin/gone is missing")
	target = ""
	run("config", "branch.docs.gh-merge-base", "release")
	check("Run review start")
	run("switch", "-q", "-c", "topic", "main")
	head := commit("a.go")
	check("Run review start")

	review := filepath.Join(Ledger("example/demo"), "review-1")
	child := filepath.Join(review, "codex")
	write(t, filepath.Join(review, "run.json"), fmt.Sprintf(`{"mode":"coordination","trigger":{"type":"local.review","branch":"topic","head":%q,"base_sha":%q,"reviewer_slots":[{"run_id":"codex","routing":{"kind":"codex"}}]}}`, head, base))
	write(t, filepath.Join(child, "status.json"), `{"run_id":"codex","state":"completed"}`)
	write(t, filepath.Join(child, "report.md"), "判定: 合格\n")
	status := `{"state":%q,"children":{"codex":{"run_dir":%q}}}`
	write(t, filepath.Join(review, "status.json"), fmt.Sprintf(status, "running", child))
	check("Run review finish.")
	write(t, filepath.Join(review, "status.json"), fmt.Sprintf(status, "completed", child))
	check("")
	run("push", "-q", remote, base+":refs/heads/topic")
	check("")
	// Pushed from another clone, so this one has no trace of the commit.
	other := t.TempDir()
	run("clone", "-q", "-b", "topic", remote, other)
	run("-C", other, "commit", "-q", "--allow-empty", "-m", "elsewhere")
	run("-C", other, "push", "-q")
	check("missing here")
	run("config", "remote.origin.url", remote+"-gone")
	check("Cannot read the pushed branch")
	run("config", "remote.origin.url", remote)
	commit("b.go")
	check("Run review rereview")
}
