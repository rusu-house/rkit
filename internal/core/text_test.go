package core

import (
	"strings"
	"testing"
	"unicode"
)

func TestRedactUnicodeWhitespace(t *testing.T) {
	for ch := rune(0); ch <= unicode.MaxRune; ch++ {
		if !unicode.IsSpace(ch) {
			continue
		}
		sep := string(ch)
		for _, ex := range []string{
			"password~=~HIDDEN~ok",
			"Authorization~:~Basic~HIDDEN~ok",
			"Bearer~HIDDEN~ok",
			"cmd~--token~HIDDEN~ok",
			"APP_KEY~:~HIDDEN~ok",
			`"secret"~:~"HIDDEN"~ok`,
		} {
			input := strings.ReplaceAll(ex, "~", sep)
			if got, want := Redact(input), strings.Replace(input, "HIDDEN", "[REDACTED]", 1); got != want {
				t.Errorf("U+%04X: got %q, want %q", ch, got, want)
			}
		}
	}
}

func TestSanitizeSummary(t *testing.T) {
	input := "password　= DEMO_A Bearer\u00a0DEMO_B Authorization　: Basic DEMO_C"
	want := "password　= [REDACTED] Bearer\u00a0[REDACTED] Authorization　: Basic [REDACTED]"
	if got := Sanitize(input, -1); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	lines := "run --password\n\nDEMO_D\r\n--token\n---\nAuthorization:\nBasic\nDEMO_E\n\"secret\":\n\"DEMO_F\"\n"
	if got := Sanitize(lines, -1); strings.Count(got, "\n") != strings.Count(lines, "\n") || strings.Contains(got, "DEMO_") {
		t.Fatalf("line breaks or values changed: %q", got)
	}
}
