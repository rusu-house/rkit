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
	for input, want := range map[string]string{
		"password=abc\x7fHIDDEN ok\x7f":     "password=[REDACTED] ok ",
		"password=abc\u009bHIDDEN ok\u009b": "password=[REDACTED] ok ",
		"password\x01=\x01HIDDEN ok\t\n":    "password = [REDACTED] ok\t\n",
		"password\x7f=HIDDEN ok":            "password =[REDACTED] ok",
		"token: DB_PASS:\u009b HIDDEN ok":   "token: [REDACTED] [REDACTED] ok",
		"--token\x7fHIDDEN ok":              "--token [REDACTED] ok",
		"Bearer\u0080HIDDEN ok":             "Bearer [REDACTED] ok",
	} {
		if got := Sanitize(input, -1); got != want {
			t.Errorf("Sanitize(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestRedactChainedKeys(t *testing.T) {
	for input, want := range map[string]string{
		"pwd=password: HIDDEN ok":              "pwd=[REDACTED] [REDACTED] ok",
		"token:  --token HIDDEN ok":            "token:  [REDACTED] [REDACTED] ok",
		"token:\nDB_PASS: HIDDEN ok":           "token:\n[REDACTED] [REDACTED] ok",
		"DB_PASS: DB_KEY: HIDDEN ok":           "DB_PASS: [REDACTED] [REDACTED] ok",
		"Authorization: DB_PASS: HIDDEN ok":    "Authorization: [REDACTED] [REDACTED] ok",
		"Bearer DB_PASS: HIDDEN ok":            "Bearer [REDACTED] [REDACTED] ok",
		"Bearer Bearer abc+def/ghi= ok":        "Bearer [REDACTED] [REDACTED] ok",
		"token: Bearer Bearer abc+def/ghi= ok": "token: Bearer [REDACTED] [REDACTED] ok",
		"token=Bearer abc+def/ghi= ok":         "token=Bearer [REDACTED] ok",
		"Bearer abc+def/ghi= ok":               "Bearer [REDACTED] ok",
		"Bearer トークンで認証する":                     "Bearer トークンで認証する",
		`--token "secret": "HIDDEN" ok`:        `--token [REDACTED] "[REDACTED]" ok`,
		"password=DB_PASS=HIDDEN ok":           "password=[REDACTED] ok",
	} {
		if got := Redact(input); got != want {
			t.Errorf("Redact(%q) = %q, want %q", input, got, want)
		}
	}
}
