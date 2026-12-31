package pr

import (
	"path/filepath"
	"testing"

	"rkit/internal/core"
	"rkit/internal/review"
	"rkit/internal/run"
)

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitText(dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

// Work locally. Only look up the push destination, never contact a remote.
func TestPushRepository(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q", "--template=", "-b", "main")
	for _, remote := range []string{"origin", "tracking", "default", "push"} {
		mustGit(t, dir, "remote", "add", remote, "https://github.com/example/"+remote)
	}
	mustGit(t, dir, "remote", "set-url", "--push", "push", "git@github.com:Fork/Project.git")
	check := func(remote, want string) {
		t.Helper()
		if got := review.Repository(dir, remote, "feature"); got != want {
			t.Errorf("review for %q: got %q, want %q", remote, got, want)
		}
		if got := core.PushRepository(dir, remote, "feature", core.Git); got != want {
			t.Errorf("push for %q: got %q, want %q", remote, got, want)
		}
	}
	check("", "example/origin")
	mustGit(t, dir, "config", "branch.feature.remote", "tracking")
	check("", "example/tracking")
	mustGit(t, dir, "config", "remote.pushDefault", "default")
	check("", "example/default")
	mustGit(t, dir, "config", "branch.feature.pushRemote", "push")
	check("", "fork/project")
	check("origin", "example/origin")
	check("https://github.com/Other/Repo.git/", "other/repo")
	check("git@github.com:Other/Repo", "other/repo")
	check("missing", "")
	check("https://example.invalid/org/project", "")
}

func TestReviewAndPRShareLedger(t *testing.T) {
	t.Setenv("RKIT_STATE_DIR", t.TempDir())
	pr := pullInOutput.FindStringSubmatch("https://github.com/example/demo/pull/12")
	if pr == nil {
		t.Fatal("PR URL not recognized")
	}
	dir := run.RepoDir("example/demo")
	if filepath.Base(dir) != "example-demo-e9ae72b8" || ledger(pr) != filepath.Join(dir, "github-pr-12") {
		t.Fatalf("review %s and monitor %s must retain the existing session paths", dir, ledger(pr))
	}
	if run.RepoDir("") != "" {
		t.Error("created a path without a repository")
	}
}
