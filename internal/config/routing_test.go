package config

import (
	"os"
	"path/filepath"
	"rkit/internal/core"
	"strings"
	"testing"
)

func TestReviewTeam(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RKIT_ROOT", root)
	const both = "codex claude"
	for _, tc := range []struct {
		name, policy, reviewers string
		selector                []string
		routine                 bool
		want                    string // empty means the request must fail
	}{
		{"default", "", "", nil, true, both},
		{"default-selection", "", "", []string{"codex"}, true, ""},
		{"all", "all", "", []string{"auto"}, true, ""},
		{"unspecified", "one-or-all", "", nil, true, both},
		{"routine", "one-or-all", "", []string{"auto"}, true, "codex"},
		{"reordered", "one-or-all", `["claude","codex"]`, []string{"auto"}, true, "claude"},
		{"protected-or-unknown", "one-or-all", "", []string{"auto"}, false, both},
		{"explicit", "one-or-all", "", []string{"claude"}, false, "claude"},
		{"empty", "one-or-all", "", []string{""}, true, ""},
		{"unknown", "one-or-all", "", []string{"missing"}, true, ""},
		{"duplicate", "one-or-all", `["codex","codex"]`, nil, true, ""},
		{"no-candidates", "one-or-all", `[]`, nil, true, ""},
		{"bad-policy", "first", "", nil, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := ""
			if tc.policy != "" {
				policy = `"review_selection":"` + tc.policy + `",`
			}
			reviewers := tc.reviewers
			if reviewers == "" {
				reviewers = `["codex","claude"]`
			}
			file := filepath.Join(t.TempDir(), "settings.json")
			if err := os.WriteFile(file, []byte("{"+policy+`"workers":{"reviewers":`+reviewers+"}}"), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("RKIT_CONFIG", file)
			if tc.name == "routine" || tc.name == "protected-or-unknown" || tc.name == "default" {
				auto, err := DefaultReviewTeam(tc.routine)
				if err != nil || len(auto) != len(strings.Fields(tc.want)) {
					t.Fatalf("automatic team %v: %v", auto, err)
				}
			}
			team, err := ReviewTeam(tc.selector, tc.routine)
			var got []string
			for _, seat := range team {
				got = append(got, core.Str(seat["kind"]))
			}
			if (err != nil) != (tc.want == "") || strings.Join(got, " ") != tc.want {
				t.Fatalf("got %v, %v, want %q", got, err, tc.want)
			}
		})
	}
}
