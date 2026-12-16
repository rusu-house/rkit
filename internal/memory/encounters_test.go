package memory

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestEncounter(t *testing.T) {
	isolateGitSettings(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", filepath.Join(base, "codex"))
	t.Setenv("CLAUDE_HOME", filepath.Join(base, "claude"))
	t.Setenv("RKIT_STATE_DIR", filepath.Join(base, "state"))
	repo := filepath.Join(base, "repo")
	if _, err := localGit(base, "init", "-q", repo); err != nil {
		t.Fatal(err)
	}
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	p, err := locate(repo)
	if err != nil {
		t.Fatal(err)
	}
	encounter := func(failure, file, task string) []string { return agentIDs(p.encounter(failure, file, task)) }
	if len(encounter("test", "", "task")) > 0 {
		t.Fatal("unapproved")
	}
	if _, err := os.Stat(filepath.Join(base, "state", "memory")); !os.IsNotExist(err) {
		t.Fatal("created state for an unapproved repository")
	}
	if err := p.store(false, true, func(s *state) error {
		for _, id := range []string{"compatibility", "boundary", "stale-check"} {
			s.Ledger = append(s.Ledger, incident{Issue: id, Task: core.Digest("prior")})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	run := func(args string, success bool) string {
		t.Helper()
		var out bytes.Buffer
		err := runMemory(strings.Fields(args), &out, func(summary string) bool {
			if strings.Contains(summary, "モデルに送信") != strings.Contains(args, "--agent") {
				t.Fatal("missing or unexpected agent consent", summary)
			}
			return true
		})
		if (err == nil) != success {
			t.Fatalf("%s: %v", args, err)
		}
		return out.String()
	}
	records := func(n int) []exposure {
		t.Helper()
		data := run("export", true)
		var s state
		if strings.Contains(data, "private-session") || json.Unmarshal([]byte(data), &s) != nil || len(s.Exposures) != n {
			t.Fatal(data)
		}
		return s.Exposures
	}
	run("approve --issue prefer-tests --personal --failure test --agent", false)
	run("approve --issue prefer-tests --personal --failure test", true)
	run("approve --issue compatibility --failure test", true)
	if len(encounter("test", "", "private-session")) != 0 {
		t.Fatal("implicit model delivery")
	}
	first := records(1)[0]
	if first.Issue != "compatibility" || first.Assessed || first.Task != core.Digest("private-session") {
		t.Fatal(first)
	}
	run("observe --issue boundary --task-id hash:"+first.Task+" --outcome pass", false)
	run("observe --issue compatibility --task-id hash:"+core.Digest("another")+" --outcome pass", false)
	run("observe --issue compatibility --task-id hash:"+first.Task+" --outcome pass --seconds 15", true)
	run("observe --issue compatibility --task-id private-session --outcome pass", true)
	run("approve --issue compatibility --failure test --agent", true)
	run("approve --issue boundary --failure test --agent", true)
	want := []string{"boundary", "compatibility"}
	if !slices.Equal(encounter("test", "", ""), want) {
		t.Fatal("missing delivery without task ID")
	}
	if len(encounter("lint", "", "another")) != 0 {
		t.Fatal("unrelated failure")
	}
	records(1)
	var workers sync.WaitGroup
	for i := 0; i < 6; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if got := encounter("test", "", "private-session"); !slices.Equal(got, want) {
				t.Error(got)
			}
		}()
	}
	workers.Wait()
	rows := records(2)
	if !rows[0].Assessed || rows[0].At != first.At || rows[0].Seconds == nil || *rows[0].Seconds != 15 || rows[1].Assessed {
		t.Fatal("lost assessment or counted pending as successful", rows)
	}
	review := filepath.Join(base, "state", "runs", "scope", "review")
	if err := os.MkdirAll(filepath.Join(review, "artifacts"), 0700); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		"run.json":                `{"trigger":{"repo_id":"` + p.key + `"},"kind":"review","run_id":"review","created_at":"2026-01-01T00:00:00Z"}`,
		"artifacts/findings.json": `{"findings":[{"id":"found"}]}`,
	} {
		if err := os.WriteFile(filepath.Join(review, path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	retro := "retro --issue boundary --evidence test --candidate " + core.Digest("review/found") + " --task-id hash:"
	run(retro+core.Digest("unknown"), false)
	run(retro+rows[1].Task, true)
	if !records(2)[1].Assessed {
		t.Fatal("retro did not assess existing exposure")
	}
	run("observe --issue boundary --task-id hash:"+rows[1].Task+" --outcome pass", false)
	run("approve --issue stale-check --path file --agent", true)
	if len(encounter("", "file", "other")) != 0 {
		t.Fatal("file without diff")
	}
	if err := os.WriteFile(filepath.Join(repo, "file"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if len(encounter("", "unrelated", "other")) != 0 {
		t.Fatal("unrelated file")
	}
	if !slices.Equal(encounter("", "file", "other"), []string{"stale-check"}) {
		t.Fatal("missing changed file")
	}
	run("disable --issue stale-check", true)
	if len(encounter("", "file", "different")) != 0 {
		t.Fatal("disabled rule")
	}
	records(3)
	// An approval waiting for terminal input cannot stall an encounter, or
	// overwrite an intervening disable.
	err = runMemory(strings.Fields("approve --issue compatibility --failure lint --agent"), io.Discard, func(string) bool {
		if !slices.Equal(encounter("test", "", "prior"), want) {
			t.Fatal("missing previously confirmed events")
		}
		run("disable --issue compatibility", true)
		return true
	})
	if err == nil {
		t.Fatal("applied stale approval")
	}
	for _, row := range records(5)[3:] {
		if !row.Assessed {
			t.Fatal("ignored confirmed incident")
		}
	}
	if !slices.Equal(encounter("test", "", "prior"), []string{"boundary"}) {
		t.Fatal("disable lost")
	}
	run("approve --issue boundary --failure test", true)
	if len(encounter("test", "", "prior")) != 0 {
		t.Fatal("local approval retained model delivery")
	}
}

func TestCatalogIssue(t *testing.T) {
	var out bytes.Buffer
	for id, hint := range advice {
		out.Reset()
		if err := runMemory([]string{"catalog", "--issue", id}, &out, nil); err != nil || out.String() != hint+"\n" {
			t.Fatal(id, out.String(), err)
		}
	}
	out.Reset()
	if err := runMemory([]string{"catalog", "--issue", "stale-check; other"}, &out, nil); err == nil || out.Len() != 0 {
		t.Fatal("accepted invalid issue")
	}
	if err := runMemory([]string{"catalog"}, &out, nil); err != nil || !json.Valid(out.Bytes()) {
		t.Fatal("missing full catalog", err)
	}
}

func TestLiteralHashTask(t *testing.T) {
	old := core.Digest("hash:task01")
	s := state{Exposures: []exposure{{Issue: "boundary", Task: old}}}
	if got, err := s.taskID("boundary", "hash:task01"); err != nil || got != old {
		t.Fatal(got, err)
	}
	if _, err := s.taskID("boundary", "hash:task02"); err == nil {
		t.Fatal("unknown reference")
	}
}
