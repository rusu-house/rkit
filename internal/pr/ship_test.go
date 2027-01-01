package pr

import (
	"os"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/testkit"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	testkit.Isolate()
	os.Exit(m.Run())
}

func TestShipBranchOnly(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	mustGit(t, root, "init", "-q", "--template=", "-b", "feature")
	mustGit(t, root, "init", "--bare", "--template=", remote)
	mustGit(t, root, "config", "user.name", "test")
	mustGit(t, root, "config", "user.email", "test@example.org")
	mustGit(t, root, "commit", "--allow-empty", "-qm", "base")
	mustGit(t, root, "remote", "add", "origin", remote)
	mustGit(t, root, "config", "push.followTags", "true")
	mustGit(t, root, "tag", "-a", "v0.0.1", "-m", "private")
	s := shipment{landing: landing{cwd: root, head: mustGit(t, root, "rev-parse", "HEAD"), branch: "feature"}}
	if err := s.pushBranch(); err != nil {
		t.Fatal(err)
	}
	if got := mustGit(t, root, "ls-remote", "--refs", "origin"); got != s.head+"\trefs/heads/feature" {
		t.Fatal(got)
	}
}

func TestShipLocksOneWorktree(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	root := t.TempDir()
	other := filepath.Join(t.TempDir(), "other")
	for _, args := range [][]string{
		{"init", "-q", "--template=", "-b", "feature"},
		{"-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "--allow-empty", "-qm", "base"},
		{"worktree", "add", "-qb", "other", other},
	} {
		mustGit(t, root, args...)
	}
	first, err := lockWorktree(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockWorktree(root); err == nil || !strings.Contains(err.Error(), "Another pr ship is running in "+root) {
		t.Fatal(err)
	}
	second, err := lockWorktree(other)
	if err != nil {
		t.Fatal("blocked another worktree:", err)
	}
	second.Close()
	first.Close()
	again, err := lockWorktree(root)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
}

func TestShipRefusesMovedMain(t *testing.T) {
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	dir := t.TempDir()
	remote, root := filepath.Join(dir, "remote.git"), filepath.Join(dir, "work")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	// Serve the GitHub URL from a local repository instead of the network.
	t.Setenv("GIT_ALLOW_PROTOCOL", "file:ssh")
	ssh := filepath.Join(dir, "ssh")
	testkit.Command(t, ssh, "#!/bin/sh\nexec git upload-pack '"+remote+"'\n")
	mustGit(t, root, "init", "-q", "--template=", "-b", "feature")
	mustGit(t, root, "init", "-q", "--bare", "--template=", remote)
	mustGit(t, root, "config", "user.name", "test")
	mustGit(t, root, "config", "user.email", "test@example.org")
	mustGit(t, root, "config", "core.sshCommand", "'"+ssh+"'")
	mustGit(t, root, "commit", "--allow-empty", "-qm", "base")
	base := mustGit(t, root, "rev-parse", "HEAD")
	mustGit(t, root, "commit", "--allow-empty", "-qm", "merged by another run")
	mustGit(t, root, "remote", "add", "origin", "git@github.com:example/project.git")
	mustGit(t, root, "push", "-q", remote, "HEAD:refs/heads/main")
	mustGit(t, root, "reset", "-q", "--hard", base)
	mustGit(t, root, "commit", "--allow-empty", "-qm", "change")
	mustGit(t, root, "update-ref", "refs/remotes/origin/main", base)

	calls := filepath.Join(dir, "calls")
	gh := "#!/bin/sh\necho \"$*\" >> '" + calls + "'\n"
	testkit.Command(t, filepath.Join(dir, "gh"), gh)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	linked := filepath.Join(dir, "linked")
	mustGit(t, root, "switch", "-qc", "other")
	mustGit(t, root, "worktree", "add", "-q", linked, "feature")
	l, err := preflight(linked, false)
	if err != nil {
		t.Fatal(err)
	}
	s := shipment{landing: l, base: base, repo: "example/project"}
	lock, err := core.Lock(filepath.Join(root, ".git", "rkit-merge.lock"), false)
	if err != nil {
		t.Fatal(err)
	}
	if merged, err := s.mergeNow(pull{number: "1"}); merged || err != nil {
		t.Fatal("did not yield to another merge:", merged, err)
	}
	lock.Close()
	mustGit(t, root, "config", "core.hooksPath", dir)
	hook := "#!/bin/sh\n[ \"$1\" != prepared ] || sleep 0.2\n"
	testkit.Command(t, filepath.Join(dir, "reference-transaction"), hook)
	fetched := make(chan error, 2)
	for range 2 {
		go func() { fetched <- s.fetchMain() }()
	}
	for range 2 {
		if err := <-fetched; err != nil {
			t.Fatal("two runs fetched main at the same time:", err)
		}
	}
	if _, err := s.mergeNow(pull{number: "1"}); err == nil || !strings.Contains(err.Error(), "Branch or base changed") {
		t.Fatal("expected a refusal because main moved:", err)
	}
	if _, err := os.Stat(calls); !os.IsNotExist(err) {
		t.Fatal("called gh after main moved")
	}
}

func TestShipReadiness(t *testing.T) {
	s := shipment{landing: landing{head: "abc", branch: "feature"}, base: "base"}
	pass := []object{{"workflow": "CI", "bucket": "pass"}}
	for _, tc := range []struct {
		field string
		value any
	}{
		{"state", "CLOSED"}, {"headRefOid", "other"}, {"headRefName", "other"},
		{"baseRefName", "other"}, {"baseRefOid", "new"}, {"isDraft", true},
		{"reviewThreads", connection([]any{object{"id": "missing", "isResolved": false}}, "")},
		{"reviews", object{"nodes": []any{}, "pageInfo": object{"hasPreviousPage": true}}},
		{"reviewDecision", "CHANGES_REQUESTED"}, {"reviewRequests", object{"totalCount": 1}},
		{"mergeStateStatus", "BLOCKED"}, {"mergeable", "CONFLICTING"}, {"isCrossRepository", true},
	} {
		t.Run(tc.field, func(t *testing.T) {
			raw := openPull()
			raw[tc.field] = tc.value
			if ok, _ := s.ready(readPull(t, raw), pass, true); ok {
				t.Fatalf("accepted %s=%v", tc.field, tc.value)
			}
		})
	}
	for _, field := range []string{"isDraft", "reviewDecision", "reviews", "reviewRequests", "isCrossRepository"} {
		t.Run("missing "+field, func(t *testing.T) {
			raw := openPull()
			delete(raw, field)
			if ok, _ := s.ready(readPull(t, raw), pass, true); ok {
				t.Fatalf("accepted missing %s", field)
			}
		})
	}
	pr := readPull(t, openPull())
	for _, bucket := range []string{"pending", "fail", "cancel", "skipping", ""} {
		if ok, _ := s.ready(pr, []object{{"bucket": bucket}}, true); ok {
			t.Fatal(bucket)
		}
	}
	if ok, _ := s.ready(pr, nil, false); ok {
		t.Fatal("no checks")
	}
	if ok, err := s.ready(pr, nil, true); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := s.ready(pr, pass, false); !ok || err != nil {
		t.Fatal(ok, err)
	}
	s.human = true
	if ok, _ := s.ready(pr, pass, false); ok {
		t.Fatal("no approval")
	}
}

func TestShipReviews(t *testing.T) {
	s := shipment{landing: landing{head: "abc", branch: "feature"}, base: "base"}
	pr := readPull(t, openPull())
	for _, check := range []object{{"name": "Devin Review", "workflow": "ci", "bucket": "pass"}, {"name": "CodeRabbit", "bucket": "pass"}, {"name": "ci", "workflow": "other", "bucket": "pass"}} {
		if yes, _ := s.ready(pr, []object{check}, false); yes {
			t.Fatal("unverified CI", check)
		}
	}
	s.workflow = "build"
	if yes, _ := s.ready(pr, []object{{"name": "smoke", "workflow": "Build", "bucket": "pass"}}, false); !yes {
		t.Fatal("configured workflow not counted")
	}
	s.workflow = ""
	row := func(kind, commit, state string) object {
		return object{"state": state, "author": object{"login": "reader", "__typename": kind}, "commit": object{"oid": commit}}
	}
	reject := row("User", "abc", "CHANGES_REQUESTED")
	accept := row("User", "abc", "APPROVED")
	fakeUser := row("User", "abc", "APPROVED")
	core.Obj(fakeUser["author"])["login"] = "helper[bot]"
	for _, tc := range []struct {
		name        string
		human, want bool
		rows        []any
	}{
		{"change requested", false, false, []any{reject}},
		{"comment after rejection", false, false, []any{reject, object{"state": "COMMENTED"}}},
		{"old commit", true, false, []any{row("User", "old", "APPROVED")}},
		{"bot account", true, false, []any{row("Bot", "abc", "APPROVED")}},
		{"bot login", true, false, []any{fakeUser}},
		{"current approval", true, true, []any{accept}},
		{"approval after rejection", true, true, []any{reject, accept}},
		{"rejection after approval", true, false, []any{accept, reject}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := openPull()
			core.Obj(raw["reviews"])["nodes"] = tc.rows
			candidate := s
			candidate.human = tc.human
			got, err := candidate.ready(readPull(t, raw), []object{{"name": "build", "workflow": "ci", "bucket": "pass"}}, false)
			if got != tc.want {
				t.Fatalf("got %v, %v", got, err)
			}
		})
	}
	t.Run("approval from the author", func(t *testing.T) {
		raw := openPull()
		raw["author"] = object{"login": "READER"}
		core.Obj(raw["reviews"])["nodes"] = []any{accept}
		candidate := s
		candidate.human = true
		if ok, err := candidate.ready(readPull(t, raw), nil, true); ok || err == nil || !strings.Contains(err.Error(), "human approval") {
			t.Fatalf("self-approval: %v, %v", ok, err)
		}
	})
}

func TestSubjectOfSignedCommit(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "--template="}, {"config", "user.name", "test"}, {"config", "user.email", "test@example.org"}} {
		mustGit(t, root, args...)
	}
	testkit.SignCommits(t, root)
	mustGit(t, root, "commit", "-q", "--allow-empty", "-m", "Fix the parser")
	if got := core.Git(root, "log", "-1", "--format=%s"); got == "Fix the parser" {
		t.Fatal("the fixture prints no signature")
	}
	if got := subject(root, "HEAD"); got != "Fix the parser" {
		t.Fatalf("%q", got)
	}
}
