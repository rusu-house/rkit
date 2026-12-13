package memory

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScopedCandidates(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{"HOME": home, "RKIT_STATE_DIR": home + "/state", "CODEX_HOME": home + "/codex", "CLAUDE_HOME": home + "/claude"} {
		t.Setenv(key, value)
	}
	root := home + "/repo"
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	signal := `{"cwd":"` + root + `","ts":"2026-01-01T12:00:00+01:00","task_id":"private-task","category":"test","command":"private-command"}` + "\n"
	codex := home + "/codex/rkit/learnings/signals.jsonl"
	write(codex, signal+signal+strings.Replace(signal, root, root+"-other", 1)+strings.Replace(signal, "test", "private-category", 1)+strings.Replace(signal, root, "", 1)+strings.Replace(signal, "2026-01-01", "invalid", 1))
	claude := home + "/claude/learnings/signals.jsonl"
	write(claude, strings.Replace(signal, "task_id", "session", 1))
	dir := home + "/state/runs/scope/one"
	run := `{"cwd":"` + root + `","kind":"review","task_id":"private-task","run_id":"one","created_at":"2026-01-01T11:00:00Z"}`
	report := `{"findings":[{"id":"private-1","summary":"private-summary"},{"id":"private-2"},{"id":"private-2"}]}`
	write(dir+"/run.json", run)
	write(dir+"/artifacts/findings.json", report)
	write(home+"/state/runs/another/two/run.json", strings.ReplaceAll(strings.ReplaceAll(run, root, root+"-other"), "one", "two"))
	write(home+"/state/runs/another/two/artifacts/findings.json", report)

	list, err := candidates(root)
	if err != nil || len(list) != 4 {
		t.Fatal(list, err)
	}
	for _, c := range list {
		if c.Task != digest("private-task") || c.At != "2026-01-01T11:00:00Z" {
			t.Fatal(c)
		}
	}
	if list[0].Source != "codex" || list[1].Source != "claude" || list[2].Source != "review" || list[2].ID != digest("one/private-1") || list[3].ID != digest("one/private-2") {
		t.Fatal(list)
	}
	if encoded, err := json.Marshal(list); err != nil || strings.Contains(string(encoded), "private") || strings.Contains(string(encoded), root) {
		t.Fatal("source text escaped metadata boundary")
	}

	for _, p := range []string{codex, filepath.Dir(claude), dir + "/artifacts"} {
		if err := os.Rename(p, p+".original"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(p+".original", p); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := candidates(root); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
}
