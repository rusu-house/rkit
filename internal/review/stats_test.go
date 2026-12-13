package review

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewerImpact(t *testing.T) {
	head := strings.Repeat("a", 40)
	root := t.TempDir()
	dir := filepath.Join(root, "review")
	write(t, filepath.Join(dir, "run.json"), `{"created_at":"2026-01-02T00:00:00Z","mode":"coordination","trigger":{"type":"local.review","head":"`+head+`","reviewer_slots":[{"run_id":"one","routing":{"kind":"codex"}},{"run_id":"two","routing":{"kind":"codex"}}]}}`)
	write(t, filepath.Join(dir, "status.json"), `{"state":"completed"}`)
	first := filepath.Join(root, "one")
	second := filepath.Join(root, "two")
	write(t, filepath.Join(first, "report.md"), "判定: 要修正 — 対象 aaaaaaa\n**R1 / 境界 / 必ず直す / ./a.go:2-5**\nfirst\n**R2 / 境界 / 必ず直す / ./b.go:5**\nsecond\n")
	write(t, filepath.Join(second, "report.md"), "判定: 要修正 — 対象 "+head+"\n**R1 / 目的が未達 / 必ず直す / a.go:2**\noverlap\n**R2 / 境界 / 必ず直す / a.go:4**\nnew\n**R3 / 境界 / 必ず直す / a.go:4**\nrepeat\n**R4 / 任意 / a.go:6**\nminor\n")
	write(t, filepath.Join(second, "events.jsonl"), `{"type":"native.usage","duration_ms":11,"tokens":5,"cost_usd":null}
{"type":"native.usage","duration_ms":2,"tokens":3,"cost_usd":0.2}
`)
	teams := collect(root, "2026-01-02")["by_team_size"].(map[int]*teamStats)
	team := teams[2]
	if team == nil || team.Comparable != 1 || team.Reviews != 1 {
		t.Fatal(team)
	}
	a, b := team.Slots[0], team.Slots[1]
	if a.Added != 2 || a.Exclusive != 1 || a.Tokens.Sum != nil || b.Added != 1 || b.Exclusive != 1 || b.Locations != 2 || b.Calls != 2 || b.Cost.Sum != nil || b.Duration.Sum == nil || *b.Duration.Sum != 13 || b.Tokens.Sum == nil || *b.Tokens.Sum != 8 {
		t.Fatal(a, b)
	}
	if len(collect(root, "2026-01-03")["by_team_size"].(map[int]*teamStats)) != 0 {
		t.Fatal("outside observation period")
	}
}

func TestIncompleteComparison(t *testing.T) {
	r := fixture(t)
	l := r.build()
	l.Head = strings.Repeat("a", 40)
	l.Reviewers[0].Rounds[0].Target = "aaaaaaa"
	second := &l.Reviewers[1].Rounds[0]
	second.Target = "aaaaaaa"
	team := teamStats{Slots: make([]slotStats, 2)}
	team.add(l) // inconclusive
	second.Verdict = pass
	second.Target = "bbbbbbb"
	team.add(l) // different target
	second.Target = "aaaaaaa"
	team.add(l) // only the initial finding counts
	l.Reviewers[1].Rounds = nil
	team.add(l) // missing
	if team.Comparable != 1 || team.Reviews != 4 || team.Slots[0].Added != 1 || team.Slots[0].Reports != 12 {
		t.Fatal(team)
	}
}
