package shell

import "testing"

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
