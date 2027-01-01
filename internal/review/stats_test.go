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
	write(t, filepath.Join(first, "events.jsonl"), `{"type":"task.measured","duration_ms":99,"tokens":42,"cost_usd":1}
{"type":"native.usage","duration_ms":0,"cost_usd":0}
`)
	write(t, filepath.Join(second, "events.jsonl"), `{"type":"native.usage","duration_ms":11,"tokens":5,"cost_usd":null}
{"type":"native.usage","duration_ms":2,"tokens":3,"cost_usd":0.2}
`)
	teams := collect(root, "2026-01-02").ByTeamSize
	team := teams[2]
	if team == nil || team.Comparable != 1 || team.Reviews != 1 {
		t.Fatal(team)
	}
	a, b := team.Slots[0], team.Slots[1]
	if a.Added != 2 || a.Exclusive != 1 || b.Added != 1 || b.Exclusive != 1 || b.Locations != 2 {
		t.Fatalf("overlap by starting line: %+v, %+v", a, b)
	}
	if a.Calls != 1 || a.Tokens.Sum != nil || a.Tokens.Count != 0 || a.Cost.Sum == nil || *a.Cost.Sum != 0 || a.Cost.Count != 1 || a.Duration.Sum == nil || *a.Duration.Sum != 0 {
		t.Fatalf("missing tokens and measured zeroes: %+v", a)
	}
	if b.Calls != 2 || b.Cost.Sum != nil || b.Cost.Count != 0 || b.Duration.Sum == nil || *b.Duration.Sum != 13 || b.Tokens.Sum == nil || *b.Tokens.Sum != 8 || b.Tokens.Count != 1 {
		t.Fatalf("partially priced calls: %+v", b)
	}
	if len(collect(root, "2026-01-03").ByTeamSize) != 0 {
		t.Fatal("outside observation period")
	}
}

func TestFirstRoundComparison(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		edit                  func(*ledger)
		comparable, locations int
	}{
		{"same head", func(*ledger) {}, 1, 1},
		{"all pass", func(l *ledger) {
			l.Reviewers[0].Rounds[0].Verdict = pass
			l.Findings = nil
		}, 1, 0},
		{"inconclusive", func(l *ledger) { l.Reviewers[1].Rounds[0].Verdict = undecided }, 0, 0},
		{"different target", func(l *ledger) { l.Reviewers[1].Rounds[0].Target = "bbbbbbb" }, 0, 0},
		{"missing report", func(l *ledger) { l.Reviewers[1].Rounds = nil }, 0, 0},
		{"duplicate reviewer", func(l *ledger) { l.Reviewers[1].ID = l.Reviewers[0].ID }, 0, 0},
		{"unknown reviewer", func(l *ledger) { l.Findings[0].Reviewer = "unknown" }, 0, 0},
		{"invalid location", func(l *ledger) { l.Findings[0].Location = "a.go:0" }, 0, 0},
		{"pass with must-fix", func(l *ledger) { l.Reviewers[0].Rounds[0].Verdict = pass }, 0, 0},
		{"missing must-fix", func(l *ledger) { l.Reviewers[1].Rounds[0].Verdict = "要修正" }, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := &ledger{
				Head: strings.Repeat("a", 40),
				Reviewers: []reviewer{
					{ID: "one", Rounds: []round{{Number: 1, Target: "AAAAAAA", Verdict: "要修正"}, {Number: 2, Verdict: pass}}},
					{ID: "two", Rounds: []round{{Number: 1, Target: "aaaaaaa", Verdict: pass}}},
				},
				Findings: []*finding{
					{Reviewer: "one", Round: 1, Severity: must, Location: "a.go:7"},
					{Reviewer: "two", Round: 2, Severity: must, Location: "later.go:1"},
				},
			}
			tc.edit(l)
			team := teamStats{Slots: make([]slotStats, 2)}
			team.add(l)
			first, second := team.Slots[0], team.Slots[1]
			if team.Reviews != 1 || first.Reports != 2 || second.Reports != len(l.Reviewers[1].Rounds) {
				t.Fatalf("lost reports: %+v", team)
			}
			if team.Comparable != tc.comparable || first.Added != tc.locations || first.Exclusive != tc.locations || first.Locations != tc.locations || second.Locations != 0 {
				t.Fatalf("first round counted incorrectly: %+v", team)
			}
		})
	}
}
