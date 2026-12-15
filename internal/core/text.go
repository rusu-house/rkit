package core

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Rust's regex engine uses Unicode White_Space for \s. Go's \s only
// covers ASCII. Use the same delimiters here and in the value scan.
const (
	spaceChars = `\p{Z}\t-\r\x{85}`
	space      = `[` + spaceChars + `]`
	nonSpace   = `[^` + spaceChars + `]`
	auth       = `\bauthorization` + space + `*[:=]` + space + `*(?:(?:bearer|basic|token)` + space + `+)*`
	flags      = `token|password|passwd|secret[_-]?key|api[_-]?key|access[_-]?key`
	names      = flags + `|pwd|secret`
	envKeys    = `(?-i:[A-Z0-9]_(?:PASS(?:PHRASE)?|KEY|PAT))`
	named      = `(?:` + names + `|` + envKeys + `)` + space + `*[:=]` + space + `*(?:bearer` + space + `+)?`
	flag       = `(?:^|` + space + `)--(?:` + flags + `)` + space + `+(?:bearer` + space + `+)?`
	bearer     = `bearer` + space + `+`
)

var keys = regexp.MustCompile(`(?i)(?:` + auth + "|" + named + `)(?P<word>` + nonSpace + `)|` + bearer + `(?P<token>[A-Za-z0-9._-]+)|` + flag + `(?P<flag>[^` + spaceChars + `:=]` + nonSpace + `*)`)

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
	word := keys.SubexpIndex("word")
	from, next := 0, -1
	for at := 0; at < len(text); {
		m := keys.FindStringSubmatchIndex(text[at:])
		if m == nil {
			break
		}
		for group := 1; group < len(m)/2; group++ {
			if m[2*group] < 0 {
				continue
			}
			start, end := at+m[2*group], at+m[2*group+1]
			if group == word {
				if start < from || start > next {
					from, next = start, len(text)
					if i := strings.IndexFunc(text[start:], unicode.IsSpace); i >= 0 {
						next = start + i
					}
				}
				end = next
			}
			spans = append(spans, [2]int{start, end})
		}
		_, size := utf8.DecodeRuneInString(text[at+m[0]:])
		at += m[0] + size
	}
	for _, pattern := range tokens {
		for _, m := range pattern.FindAllStringSubmatchIndex(text, -1) {
			spans = append(spans, [2]int{m[2], m[3]})
		}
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
	text = Redact(text)
	for i := range text {
		if limit == 0 {
			return text[:i]
		}
		limit--
	}
	return text
}
