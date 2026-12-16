package memory

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"strings"
	"testing"
)

func runMemory(argv []string, out io.Writer, confirm func(string) bool) error {
	a, err := parse(argv)
	if err != nil {
		return err
	}
	return execute(argv[0], a, out, confirm)
}

func TestLocalAdvice(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"HOME": home, "RKIT_STATE_DIR": home + "/state", "CODEX_HOME": home + "/codex", "CLAUDE_HOME": home + "/claude"} {
		t.Setenv(k, v)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)
	repo := home + "/repo"
	chdir := func(path string) {
		t.Helper()
		if err := os.Chdir(path); err != nil {
			t.Fatal(err)
		}
	}
	write := func(file, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git := func(argv ...string) {
		t.Helper()
		if _, err := localGit("", argv...); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{repo, repo + "2"} {
		write(path+"/source", "old")
		chdir(path)
		git("init", "-q")
		git("add", "source")
		git("-c", "user.name=Test", "-c", "user.email=test@example.org", "commit", "-qm", "base")
	}
	chdir(repo)
	ok := true
	cmd := func(success bool, input string) string {
		t.Helper()
		var b bytes.Buffer
		err := runMemory(strings.Fields(input), &b, func(string) bool { return ok })
		if (err == nil) != success {
			t.Fatalf("%s: %v", input, err)
		}
		return strings.TrimSpace(b.String())
	}
	expect := func(input string, expected bool) {
		t.Helper()
		if strings.Contains(cmd(true, input), advice["compatibility"]) != expected {
			t.Fatal(input)
		}
	}
	dir := home + "/state/runs/scope/review"
	write(dir+"/run.json", `{"trigger":{"repo_id":"`+RepositoryKey(repo)+`"},"cwd":"`+repo+`","kind":"review","run_id":"review","created_at":"2026-01-01T00:00:00Z"}`)
	write(dir+"/artifacts/findings.json", `{"findings":[{"id":"first","summary":"secret"},{"id":"second"}]}`)
	conf := " --issue compatibility"

	cmd(false, "approve"+conf+" --failure legacy")
	cmd(true, "retro"+conf+" --candidate "+core.Digest("review/first")+" --task-id task-private --evidence test")

	cmd(true, "retro"+conf+" --candidate "+core.Digest("review/second")+" --task-id task-private --evidence history")
	cmd(false, "retro"+conf+" --candidate "+core.Digest("review/second")+" --task-id other --evidence history")
	cmd(false, "retro"+conf+" --candidate "+core.Digest("unknown")+" --task-id task-private --evidence test")
	cmd(false, "approve"+conf+" --path ../source")
	cmd(false, "approve"+conf+" --personal --failure test")
	cmd(false, "observe"+conf+" --task-id task-private --outcome pass")
	cmd(true, "observe"+conf+" --task-id task-private --outcome incident --seconds 20")
	cmd(true, "observe"+conf+" --task-id task-private --outcome incident")
	cmd(true, "observe"+conf+" --task-id task-success --outcome pass --seconds 15")
	data := cmd(true, "export")
	var s state
	if err := json.Unmarshal([]byte(data), &s); err != nil || len(s.Ledger) != 1 || len(s.Exposures) != 2 || *s.Exposures[0].Seconds != 20 || strings.Contains(data, "secret") || strings.Contains(data, "task-private") {
		t.Fatal(data, err)
	}
	ok = false
	cmd(false, "approve"+conf+" --failure legacy")
	expect("recall --failure legacy", false)
	ok = true
	cmd(true, "approve"+conf+" --failure legacy")
	expect("recall --failure legacy", true)
	expect("recall --failure test", false)
	var msg bytes.Buffer
	notify(&msg, repo+"2", "", "legacy", "")
	notify(&msg, "", "", "legacy", "")
	if msg.Len() != 0 {
		t.Fatal("context leak")
	}
	notify(&msg, repo, "", "legacy", "")
	if msg.Len() == 0 {
		t.Fatal("missing advice")
	}
	cmd(true, "approve"+conf+" --path source")
	expect("recall", false)
	write(repo+"/other", "new")
	expect("recall", false)
	write(repo+"/source", "new")
	expect("recall", true)
	var output bytes.Buffer
	notify(&output, repo, "other", "", "")
	if output.Len() != 0 {
		t.Fatal("unrelated edit")
	}
	notify(&output, repo, "source", "", "")
	if !strings.Contains(output.String(), advice["compatibility"]) {
		t.Fatal("missing local notice")
	}
	cmd(true, "approve --personal --issue prefer-tests --failure test")
	chdir(repo + "2")
	write(repo+"2/source", "new")
	expect("recall", false)
	if !strings.Contains(cmd(true, "recall --failure test"), advice["prefer-tests"]) {
		t.Fatal("missing personal preference")
	}
	if cmd(true, "candidates") != "[]" || cmd(true, "status") != "{}" {
		t.Fatal("repository leak")
	}
	chdir(repo)
	cmd(true, "disable"+conf)
	expect("recall", false)
	cmd(true, "delete"+conf)
	if cmd(true, "status") != "{}" || cmd(true, "export") != data {
		t.Fatal("deletion touched measurements")
	}
	t.Setenv("RKIT_STATE_DIR", repo+"2/unsafe")
	cmd(false, "approve --personal --issue prefer-tests --failure test")
	t.Setenv("RKIT_STATE_DIR", repo+"/unsafe")
	cmd(false, "approve --personal --issue prefer-tests --failure test")
}
