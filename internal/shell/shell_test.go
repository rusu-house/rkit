package shell

import (
	"slices"
	"testing"
)

func TestQuotedArgumentRoundTrip(t *testing.T) {
	for _, value := range []string{"", "two words", "a'b\"c", "日本語", "one\ntwo", "a\\b", "$(command) | next", "--key=value"} {
		words, ok := Words("program " + Quote(value))
		if !ok || !slices.Equal(words, []string{"program", value}) {
			t.Errorf("argument %q became %q (ok=%t)", value, words, ok)
		}
	}
}

func TestForegroundRequiresOneCompleteCommand(t *testing.T) {
	for line, want := range map[string][]string{
		`cd dir && cd "with space" && KEY=a tool "a|b" ''`: {"tool", "a|b", ""},
		`env tool a=b`:     {"env", "tool", "a=b"},
		`tool "a\q" 'a\b'`: {"tool", `a\q`, `a\b`},
		"tool a\\\nb":      {"tool", "ab"},
		"tool 'unfinished": nil,
		"tool \\":          nil,
		"tool a | next":    nil,
		"tool && next":     nil,
		"tool a\nnext":     nil,
	} {
		if got := Foreground(line); !slices.Equal(got, want) {
			t.Errorf("Foreground(%q) = %q, want %q", line, got, want)
		}
	}
}

func TestPRCreationSkipsTextAndReadsNestedCommands(t *testing.T) {
	for line, want := range map[string]bool{
		"X=y gh --repo team/project pr create":     true,
		`print "$(/bin/gh -Rteam/project pr new)"`: true,
		"(gh pr create --draft)":                   true,
		"print 'gh pr create'":                     false,
		"cat <<'E'\ngh pr create\nE":               false,
		"gh --unknown pr create":                   false,
		"gh pr list":                               false,
	} {
		if got := CreatesPR(line); got != want {
			t.Errorf("CreatesPR(%q) = %v, want %v", line, got, want)
		}
	}
}
