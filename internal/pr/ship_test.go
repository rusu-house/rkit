package pr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShipBranchOnly(t *testing.T) {
	for _, pair := range os.Environ() {
		key, _, _ := strings.Cut(pair, "=")
		if strings.HasPrefix(key, "GIT_") {
			t.Setenv(key, "")
			os.Unsetenv(key)
		}
	}
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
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
