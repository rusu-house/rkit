package shell

import (
	"reflect"
	"testing"
)

func TestQuote(t *testing.T) {
	for word, want := range map[string]string{
		"": "''", "--model=m": "'--model=m'", "/a/b.c": "/a/b.c", "two words": "'two words'",
		"user's": `'user'\''s'`, "config{a,b}": "'config{a,b}'", "!": "'!'",
	} {
		if got := Quote(word); got != want {
			t.Errorf("%q: got %s, want %s", word, got, want)
		}
	}
}

func TestCommands(t *testing.T) {
	for script, want := range map[string][][]string{
		`a 'b & c' "d#e" # it's a note`: {{"a", "b & c", "d#e"}},
		`a '#b' \#c d#e`:                {{"a", "#b", "#c", "d#e"}},
		`a 1 >f 2>'out file' 3 2>&1; b`: {{"a", "1", "3"}, {"b"}},
		"a \"$(b c)\" \"`d e`\"":        {{"a", "$_", "$_"}, {"b", "c"}, {"d", "e"}},
		"a $(b (c))'d' `e` (f)":         {{"a", "$_d", "$_"}, {"f"}, {"b"}, {"c"}, {"e"}},
		`a "$(b "it's")" $'c\'d' && e`:  {{"a", "$_", "$c'd"}, {"e"}, {"b", "it's"}},
		"a <<'E' && b\nc 'd\nE\ne":      {{"a"}, {"b"}, {"e"}, {"c", "d"}},
		"it's broken\na b \\":           {{"its broken"}, {"a", "b"}},
		"# only a note":                 nil,
	} {
		if got := Commands(script); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", script, got, want)
		}
	}
}
