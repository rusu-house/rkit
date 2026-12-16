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
	run := func(args ...string) string {
		t.Helper()
		out, err := gitText(root, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	run("init", "-q", "--template=", "-b", "feature")
	run("init", "--bare", "--template=", remote)
	run("config", "user.name", "test")
	run("config", "user.email", "test@example.org")
	run("commit", "--allow-empty", "-qm", "base")
	run("remote", "add", "origin", remote)
	run("config", "push.followTags", "true")
	run("tag", "-a", "v0.0.1", "-m", "private")
	s := shipment{landing: landing{cwd: root, head: run("rev-parse", "HEAD"), branch: "feature"}}
	if err := s.pushBranch(); err != nil {
		t.Fatal(err)
	}
	if got := run("ls-remote", "--refs", "origin"); got != s.head+"\trefs/heads/feature" {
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
		if _, err := gitText(root, args...); err != nil {
			t.Fatal(err)
		}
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
	run := func(args ...string) string {
		t.Helper()
		out, err := gitText(root, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	// Serve the GitHub URL from a local repository instead of the network.
	t.Setenv("GIT_ALLOW_PROTOCOL", "file:ssh")
	ssh := filepath.Join(dir, "ssh")
	testkit.Command(t, ssh, "#!/bin/sh\nexec git upload-pack '"+remote+"'\n")
	run("init", "-q", "--template=", "-b", "feature")
	run("init", "-q", "--bare", "--template=", remote)
	run("config", "user.name", "test")
	run("config", "user.email", "test@example.org")
	run("config", "core.sshCommand", "'"+ssh+"'")
	run("commit", "--allow-empty", "-qm", "base")
	base := run("rev-parse", "HEAD")
	run("commit", "--allow-empty", "-qm", "merged by another run")
	run("remote", "add", "origin", "git@github.com:example/project.git")
	run("push", "-q", remote, "HEAD:refs/heads/main")
	run("reset", "-q", "--hard", base)
	run("commit", "--allow-empty", "-qm", "change")
	run("update-ref", "refs/remotes/origin/main", base)

	calls := filepath.Join(dir, "calls")
	gh := "#!/bin/sh\necho \"$*\" >> '" + calls + "'\n"
	testkit.Command(t, filepath.Join(dir, "gh"), gh)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	linked := filepath.Join(dir, "linked")
	run("switch", "-qc", "other")
	run("worktree", "add", "-q", linked, "feature")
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
	run("config", "core.hooksPath", dir)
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
	s := shipment{landing: landing{head: "abc", branch: "feat"}, base: "base"}
	data := func() object {
		return object{"state": "OPEN", "reviews": []any{}, "complete_reviews": true, "head": "abc", "head_name": "feat", "base_name": "main", "base": "base", "draft": false, "threads": []object{}, "can_probe": true}
	}
	pass := []object{{"workflow": "CI", "bucket": "pass"}}
	for k, v := range (object{"state": "CLOSED", "complete_reviews": false, "head": "other", "head_name": "other", "base_name": "other", "base": "new", "draft": true, "threads": []object{{"is_resolved": false}}, "can_probe": false, "review_decision": "CHANGES_REQUESTED"}) {
		pr := data()
		pr[k] = v
		if ok, _ := s.ready(pr, pass, true); ok {
			t.Fatal(k)
		}
	}
	for _, bucket := range []string{"pending", "fail", "cancel", "skipping", ""} {
		if ok, _ := s.ready(data(), []object{{"bucket": bucket}}, true); ok {
			t.Fatal(bucket)
		}
	}
	if ok, _ := s.ready(data(), nil, false); ok {
		t.Fatal("no checks")
	}
	if ok, err := s.ready(data(), nil, true); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := s.ready(data(), pass, false); !ok || err != nil {
		t.Fatal(ok, err)
	}
	s.human = true
	if ok, _ := s.ready(data(), pass, false); ok {
		t.Fatal("no approval")
	}
}

func TestShipReviews(t *testing.T) {
	s := shipment{landing: landing{head: "abc", branch: "feature"}, base: "base"}
	pr := object{"state": "OPEN", "head": "abc", "head_name": "feature", "base_name": "main", "base": "base", "draft": false, "threads": []object{}, "can_probe": true, "reviews": []any{}, "complete_reviews": true}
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
	for i, tc := range []struct {
		human, want bool
		rows        []any
	}{
		{false, false, []any{reject}},
		{false, false, []any{reject, object{"state": "COMMENTED"}}},
		{true, false, []any{row("User", "old", "APPROVED")}},
		{true, false, []any{row("Bot", "abc", "APPROVED")}},
		{true, true, []any{accept}},
		{true, true, []any{reject, accept}},
		{true, false, []any{accept, reject}},
	} {
		s.human = tc.human
		pr["reviews"] = tc.rows
		got, err := s.ready(pr, []object{{"name": "build", "workflow": "ci", "bucket": "pass"}}, false)
		if got != tc.want {
			t.Fatalf("case %d: got %v, %v", i, got, err)
		}
	}
}

func TestSubjectOfSignedCommit(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "--template="}, {"config", "user.name", "test"}, {"config", "user.email", "test@example.org"}} {
		if _, err := gitText(root, args...); err != nil {
			t.Fatal(err)
		}
	}
	testkit.SignCommits(t, root)
	if _, err := gitText(root, "commit", "-q", "--allow-empty", "-m", "Fix the parser"); err != nil {
		t.Fatal(err)
	}
	if got := core.Git(root, "log", "-1", "--format=%s"); got == "Fix the parser" {
		t.Fatal("the fixture prints no signature")
	}
	if got := subject(root, "HEAD"); got != "Fix the parser" {
		t.Fatalf("%q", got)
	}
}
