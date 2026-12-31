package memory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"slices"
	"strings"
	"testing"
)

func TestScopedCandidates(t *testing.T) {
	home := memoryHome(t)
	root, linked := home+"/repo", home+"/linked"
	initRepo(t, root)
	git(t, root, "worktree", "add", "--detach", linked, "HEAD")
	key := RepositoryKey(root)
	signal := `{"repo_id":"` + key + `","cwd":"` + root + `/sub","ts":"2026-01-01T12:00:00+01:00","task_id":"private-task","category":"test","command":"private-command"}` + "\n"
	legacy := strings.NewReplacer(`"repo_id":"`+key+`",`, "", root+"/sub", root, "private-task", "legacy").Replace(signal)
	other := strings.NewReplacer(key, "other", "private-task", "other").Replace(signal)
	unknown := strings.Replace(signal, `"test"`, `"private-category"`, 1)
	badTime := strings.Replace(signal, "2026-01-01", "invalid", 1)
	write(t, home+"/codex/rkit/learnings/signals.jsonl", other+legacy+unknown+badTime+signal+signal)
	write(t, home+"/claude/learnings/signals.jsonl", strings.Replace(signal, "task_id", "session", 1))

	run := `{"trigger":{"repo_id":"` + key + `"},"cwd":"` + linked + `","kind":"review","task_id":"private-task","run_id":"one","created_at":"2026-01-01T11:00:00Z"}`
	review := func(path, record string) {
		t.Helper()
		dir := home + "/state/runs/" + path
		write(t, dir+"/run.json", record)
		write(t, dir+"/artifacts/findings.json", `{"findings":[{"id":"private-1","summary":"private-summary"},{"id":" "},{"id":"private-2"},{"id":"private-2"}]}`)
	}
	review("scope/one", run)
	review("another/two", strings.NewReplacer(key, "other", "one", "two").Replace(run))
	review("scope/old", strings.NewReplacer(`"trigger":{"repo_id":"`+key+`"},`, "", "one", "old", linked, root).Replace(run))

	task := core.Digest("private-task")
	const at = "2026-01-01T11:00:00Z"
	want := []Candidate{
		{1, core.Digest("claude/" + task + "/" + at + "/test"), "claude", task, at, "test"},
		{5, core.Digest("codex/" + task + "/" + at + "/test"), "codex", task, at, "test"},
		{1, core.Digest("one/private-1"), "review", task, at, "review"},
		{3, core.Digest("one/private-2"), "review", task, at, "review"},
	}
	for _, dir := range []string{root, linked} {
		got, err := candidates(dir)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("candidates(%s) = %+v, %v; want %+v", dir, got, err, want)
		}
		if encoded, err := json.Marshal(got); err != nil || strings.Contains(string(encoded), "private") || strings.Contains(string(encoded), root) {
			t.Fatal("source text escaped metadata boundary")
		}
	}
	if err := os.Rename(root+"/.git", home+"/original.git"); err != nil {
		t.Fatal(err)
	}
	git(t, root, "init", "-q", "--template=")
	if got, err := candidates(root); err != nil || len(got) != 0 {
		t.Fatal("recreated repo", got, err)
	}
}

func TestCandidateSourcesRejectLinks(t *testing.T) {
	root := reviewRepo(t)
	home := filepath.Dir(root)
	signal := `{"repo_id":"` + RepositoryKey(root) + `","category":"test","session":"one","ts":"2026-01-01T00:00:00Z"}`
	codex := home + "/codex/rkit/learnings/signals.jsonl"
	claude := home + "/claude/learnings/signals.jsonl"
	write(t, codex, signal)
	write(t, claude, signal)
	if got, err := candidates(root); err != nil || len(got) != 4 {
		t.Fatal("before substitution", got, err)
	}
	for _, path := range []string{codex, filepath.Dir(claude), home + "/state/runs/scope/review/artifacts"} {
		if err := os.Rename(path, path+".original"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path+".original", path); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := candidates(root); err != nil || len(got) != 0 {
		t.Fatal("read through symbolic link", got, err)
	}
}
