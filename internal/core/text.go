package core

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Rust's regex engine uses Unicode White_Space for \s. Go's \s only
// covers ASCII. Use the same delimiters here and in the value scan. A control
// character may separate a key from its value or belong to the value, so the
// key rule runs once for each reading: White_Space only, with C0 added, and
// with every control character. A C0 separator may precede a value that holds
// DEL or C1.
const (
	spaceChars = `\p{Z}\t-\r\x{85}`
	gapChars   = `\p{Z}\p{Cc}`
	flags      = `token|password|passwd|secret[_-]?key|api[_-]?key|access[_-]?key`
	names      = flags + `|pwd|secret`
	envKeys    = `(?-i:[A-Z0-9]_(?:PASS(?:PHRASE)?|KEY|PAT))`
)

var keys = []*regexp.Regexp{keyRule(spaceChars), keyRule(spaceChars + `\x00-\x1f`), keyRule(gapChars)}

func keyRule(delims string) *regexp.Regexp {
	space := `[` + delims + `]`
	auth := `\bauthorization` + space + `*[:=]` + space + `*(?:(?:bearer|basic|token)` + space + `+)*`
	named := `(?:` + names + `|` + envKeys + `)` + space + `*[:=]` + space + `*(?:bearer` + space + `+)?`
	flag := `(?:^|` + space + `)--(?:` + flags + `)` + space + `+(?:bearer` + space + `+)?`
	return regexp.MustCompile(`(?i)(?:` + auth + "|" + named + `)[^` + delims + `]|bearer` + space + `+[A-Za-z0-9._-]|` + flag + `[^` + delims + `:=]`)
}

var quoted = regexp.MustCompile(`(?i)"[^"\\\n]*(?:authorization|` + names + `|` + envKeys + `)"[` + gapChars + `]*:[` + gapChars + `]*"((?:[^"\\\n]|\\.)+)"`)

var tokens = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://([^` + spaceChars + `/?#@]*:[^` + spaceChars + `/?#@]*)@`),
	regexp.MustCompile(`(eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+)`),
	regexp.MustCompile(`\b((?:gh[oprsu]_|github_pat_|sk-)[A-Za-z0-9_-]{12,})\b`),
	regexp.MustCompile(`(AKIA[0-9A-Z]{16})`),
}

// A value may consume the next key (e.g. "pwd=password: value"). Search again
// from the rune after each key so that the trailing value stays masked.
func Redact(text string) string {
	var spans [][2]int
	for _, pattern := range keys {
		from, next := 0, -1
		for _, m := range overlapping(pattern, text) {
			_, last := utf8.DecodeLastRuneInString(text[:m[1]])
			start := m[1] - last
			if start < from || start > next {
				from, next = start, len(text)
				if i := strings.IndexFunc(text[start:], unicode.IsSpace); i >= 0 {
					next = start + i
				}
			}
			spans = append(spans, [2]int{start, next})
		}
	}
	for _, m := range overlapping(quoted, text) {
		spans = append(spans, [2]int{m[2], m[3]})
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

func overlapping(pattern *regexp.Regexp, text string) [][]int {
	var found [][]int
	for at := 0; at < len(text); {
		m := pattern.FindStringSubmatchIndex(text[at:])
		if m == nil {
			break
		}
		for i := range m {
			m[i] += at
		}
		found = append(found, m)
		_, size := utf8.DecodeRuneInString(text[m[0]:])
		at = m[0] + size
	}
	return found
}

func Sanitize(text string, limit int) string {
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
