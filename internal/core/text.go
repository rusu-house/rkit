package core

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Rust's regex engine uses Unicode White_Space for \s. Go's \s only
// covers ASCII. Use the same delimiters here and in the value scan. Around
// a key, DEL and C1 controls also separate; inside a value they do not.
const (
	spaceChars = `\p{Z}\t-\r\x{85}`
	controls   = `\x{7f}-\x{9f}`
	space      = `[` + spaceChars + controls + `]`
	nonSpace   = `[^` + spaceChars + controls + `]`
	auth       = `\bauthorization` + space + `*[:=]` + space + `*(?:(?:bearer|basic|token)` + space + `+)*`
	flags      = `token|password|passwd|secret[_-]?key|api[_-]?key|access[_-]?key`
	names      = flags + `|pwd|secret`
	envKeys    = `(?-i:[A-Z0-9]_(?:PASS(?:PHRASE)?|KEY|PAT))`
	named      = `(?:` + names + `|` + envKeys + `)` + space + `*[:=]` + space + `*(?:bearer` + space + `+)?`
	flag       = `(?:^|` + space + `)--(?:` + flags + `)` + space + `+(?:bearer` + space + `+)?`
	bearer     = `bearer` + space + `+`
)

var keys = regexp.MustCompile(`(?i)(?:` + auth + "|" + named + `)` + nonSpace + `|` + bearer + `[A-Za-z0-9._-]|` + flag + `[^` + spaceChars + controls + `:=]`)

var tokens = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://([^` + spaceChars + `/?#@]*:[^` + spaceChars + `/?#@]*)@`),
	regexp.MustCompile(`(eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)`),
	regexp.MustCompile(`\b((?:gh[oprsu]_|github_pat_|sk-)[A-Za-z0-9_-]{12,})\b`),
	regexp.MustCompile(`(AKIA[0-9A-Z]{16})`),
	regexp.MustCompile(`(?i)"[^"\\\n]*(?:authorization|` + names + `|` + envKeys + `)"` + space + `*:` + space + `*"((?:[^"\\\n]|\\.)+)"`),
}

// A value may consume the next key (e.g. "pwd=password: value"). Search again
// from the rune after each key so that the trailing value stays masked.
func Redact(text string) string {
	var spans [][2]int
	from, next := 0, -1
	for at := 0; at < len(text); {
		m := keys.FindStringIndex(text[at:])
		if m == nil {
			break
		}
		_, last := utf8.DecodeLastRuneInString(text[at : at+m[1]])
		start := at + m[1] - last
		if start < from || start > next {
			from, next = start, len(text)
			if i := strings.IndexFunc(text[start:], unicode.IsSpace); i >= 0 {
				next = start + i
			}
		}
		spans = append(spans, [2]int{start, next})
		_, size := utf8.DecodeRuneInString(text[at+m[0]:])
		at += m[0] + size
	}
	for _, pattern := range tokens {
		for _, m := range pattern.FindAllStringSubmatchIndex(text, -1) {
			spans = append(spans, [2]int{m[2], m[3]})
		}
	}
	if len(spans) == 0 {
		return text
	}
	slices.SortFunc(spans, func(a, b [2]int) int { return a[0] - b[0] })
	var out strings.Builder
	shown := 0
	for i, span := range spans {
		if i == 0 || span[0] > shown {
			out.WriteString(text[shown:span[0]])
			out.WriteString("[REDACTED]")
		}
		shown = max(shown, span[1])
	}
	out.WriteString(text[shown:])
	return out.String()
}

func Sanitize(text string, limit int) string {
	text = strings.Map(func(r rune) rune {
		if r < ' ' && r != '\n' && r != '\t' {
			return ' '
		}
		return r
	}, text)
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return ' '
		}
		return r
	}, Redact(text))
	for i := range text {
		if limit == 0 {
			return text[:i]
		}
		limit--
	}
	return text
}
