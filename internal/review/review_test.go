package review

import (
	"ai-harness/internal/core"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

func write(t *testing.T, path string, text string) {
	t.Helper()
	if err := core.AtomicText(path, []byte(text)); err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) reviewRun {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "review")
	write(t, filepath.Join(dir, "run.json"), `{
 "created_at":"2026-10-12T12:00:00+00:00","mode":"coordination",
 "trigger":{"type":"local.review","head":"initial","base_sha":"base","reviewer_slots":[
 {"run_id":"first","routing":{"kind":"codex"}},
 {"run_id":"second","routing":{"kind":"codex"}}
 ]}}`)
	write(t, filepath.Join(dir, "status.json"), `{"state":"blocked"}`)
	child := filepath.Join(root, "first")
	write(t, filepath.Join(child, "followups/z/status.json"), `{"revision":2}`)
	write(t, filepath.Join(child, "followups/z/report.md"), "判定: 要修正 — 対象 abc1234\n**R1 / 目的が未達 / 必ず直す / `a.go:2`**\n@team/test が確認。\n")
	write(t, filepath.Join(child, "followups/a/status.json"), `{"revision":10}`)
	write(t, filepath.Join(child, "followups/a/report.md"), "判定: 要修正\n| R1 | 閉じた |\n**R1 / 境界 / 必ず直す / `b.go:3`**\n別のファイル。\n")
	write(t, filepath.Join(child, "report.md"), "判定: 要修正\n**R1 / 境界 / 必ず直す / `./b.go:6`**\n指摘が残っています。\n")
	write(t, filepath.Join(root, "second/report.md"), "判定: 判定不能\n")
	return load(dir)
}

func TestReport(t *testing.T) {
	text := "# Worker report\n\nDONE — 判定: 要修正 — 対象 `deadbeef`\nR1 必ず直す\n**R1 / 境界 / 必ず直す / `Makefile:7`**（関連: `code.go:8`）\n- **確認:** 期限切れ。\n**O1 / 任意**\n| R2 | まだ開いている |\n"
	got := parseReport(text, "", 1)
	if got.Verdict != "要修正" || got.Target != "deadbeef" || len(got.Findings) != 2 || got.Findings[0] != (item{"境界", "R1", "Makefile:7", must, "確認: 期限切れ"}) || len(got.Notes) != 0 || !slices.Equal(got.Closures, []mark{{"R2", open}}) {
		t.Fatalf("%+v", got)
	}
	for _, s := range []string{"前回の判定: 合格", "判定: 合格でした。", strings.Repeat("前置き\n", 5) + "判定: 合格"} {
		if got := parseReport(s, "", 1); got.Verdict != "" {
			t.Fatalf("accepted %q", s)
		}
	}
}

func TestLedger(t *testing.T) {
	r := fixture(t)
	l := r.build()
	if regular(filepath.Join(r.dir, ledgerFile)) {
		t.Fatal("listing wrote the ledger")
	}
	if len(l.Findings) != 2 || l.Findings[0].ID != "codex1-R1" || l.Findings[1].ID != "codex1-R1-r2" {
		t.Fatalf("findings: %+v", l.Findings)
	}
	if !l.confirmed(l.Findings[0]) || l.confirmed(l.Findings[1]) || l.Findings[1].Closure.Round != 3 {
		t.Fatalf("closures: %v %v", l.Findings[0].Closure, l.Findings[1].Closure)
	}
	if !strings.Contains(l.table("codex1"), "`@team/test`") {
		t.Fatal("unquoted mention")
	}
	want := []reason{{Code: "undecided", Reviewers: []string{"codex2"}}, {Code: "open-must-fix", Findings: []string{"codex1-R1", "codex1-R1-r2"}}}
	if !reflect.DeepEqual(l.blockers(), want) {
		t.Fatal(l.blockers())
	}
	var wg sync.WaitGroup
	for _, f := range l.Findings {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_, err := r.update(func(l *ledger) error { return l.dispose([]string{id}, "fixed", "1234567") })
			if err != nil {
				t.Error(err)
			}
		}(f.ID)
	}
	wg.Wait()
	want[1] = reason{Code: "unconfirmed-fix", Findings: []string{"codex1-R1-r2"}}
	if got := r.build().blockers(); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	root := filepath.Dir(r.dir)
	stats := collect(root, "2026-10-12")
	if stats["max_rounds"] != 3 || !reflect.DeepEqual(stats["must_fix"], map[string]int{"fixed_confirmed": 1, "fixed_unconfirmed": 1}) {
		t.Fatal(stats)
	}
	if collect(root, "2026-10-13")["max_rounds"] != 0 {
		t.Fatal("included earlier review")
	}
}

func TestCoverage(t *testing.T) {
	r := fixture(t)
	rv := r.build().Reviewers[0]
	ask := func(n, since, head string) object {
		return object{"run_dir": rv.dir, "round": json.Number(n), "since": since, "head": head}
	}
	requests := []any{ask("2", "initial", "replaced"), ask("2", "initial", "second"), ask("3", "second", "third")}
	if got := r.reach(requests, rv); !slices.Equal(got, []string{"base", "initial", "second", "third"}) {
		t.Fatal(got)
	}
	rv.Rounds[1].Verdict = undecided
	if got := r.reach(requests, rv); !slices.Equal(got, []string{"base", "initial"}) {
		t.Fatal(got)
	}
	rv.Rounds[0].Verdict = ""
	if got := r.reach(requests, rv); !slices.Equal(got, []string{"base"}) {
		t.Fatal(got)
	}
}

func TestPolicy(t *testing.T) {
	for _, raw := range []string{`{"routine":null}`, `{"routine":[],"routine":["src/"]}`, `{"Routine":[]}`, `{"protected":[null]}`, `{"routine":[".."]}`, `{"routine":["a//b"]}`, `{"routine":["file*"]}`, `{"routine":["file\n"]}`} {
		if _, err := parsePolicy([]byte(raw)); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	p, err := parsePolicy([]byte(`{"routine":["ui/"],"protected":["ui/cart/"]}`))
	if err != nil || !p.matches("routine", "ui/menu.txt") || p.matches("routine", "ui2/menu.txt") || !p.matches("protected", "ui/cart/submit.go") {
		t.Fatalf("policy: %v %v", p, err)
	}
	for _, path := range []string{"docs/.private/a.md", "docs/AGENTS.override.md", "docs/skill.md", "docs/login.md", "services/billing-test.rs"} {
		if !sensitive(path) {
			t.Errorf("missed %q", path)
		}
	}
}

func TestPullRequestHead(t *testing.T) {
	for cmd, want := range map[string]string{
		"gh -R owner/gh pr create -H topic":               "topic",
		"gh pr create --body '-Help' -dH=topic":           "topic",
		"gh pr create --title fix-Handle --label area/gh": "",
		"gh pr create --head 2 >log":                      "2",
	} {
		if got := sites(cmd, "/"); len(got) != 1 || got[0].branch != want || got[0].refusal != "" {
			t.Errorf("%q: %+v", cmd, got)
		}
	}
	for _, cmd := range []string{"env -u gh gh pr create --head topic", "gh pr create --head 2>log", "gh pr create --head $(date)", "gh -- pr create -H topic"} {
		if got := sites(cmd, "/"); len(got) != 1 || got[0].refusal != unreadableHead {
			t.Errorf("%q: %+v", cmd, got)
		}
	}
}

// Keep the comparison opt-in so ordinary Go tests need no Rust installation.
func TestFindingsReference(t *testing.T) {
	ref := os.Getenv("AI_HARNESS_REFERENCE")
	if ref == "" {
		t.Skip("reference executable not set")
	}
	r := fixture(t)
	root := filepath.Dir(r.dir)
	path := filepath.Join(root, "first/followups/z/report.md")
	text, err := readText(path)
	if err != nil {
		t.Fatal(err)
	}
	compare := func(got []byte, argv ...string) {
		t.Helper()
		cmd := exec.Command(ref, append([]string{"review-gate", "findings"}, argv...)...)
		cmd.Dir = root
		cmd.Env = []string{"HOME=" + root, "PATH=" + root, "AI_HARNESS_STATE_DIR=" + root}
		want, err := cmd.CombinedOutput()
		// Normalize wording changes without masking differences in the findings.
		want = bytes.ReplaceAll(want, []byte("前の回の R1 と同じ ID が、別の指摘に使われています"), []byte("Finding ID R1 already refers to a different finding"))
		want = bytes.ReplaceAll(want, []byte("。担当の再確認（"), []byte("。レビューエージェントの再確認（"))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%v: %v\nGo:\n%s\nRust:\n%s", argv, err, got, want)
		}
	}
	encode := func(v any) []byte {
		data, err := core.EncodeJSON(v, true)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	compare(encode(parseReport(text, "", 1)), "--report", path)
	l := r.build()
	compare(encode(l), r.dir)
	compare([]byte(l.table("")+"\n"), r.dir, "--markdown")
}
