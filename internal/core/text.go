package core

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Rust's regex engine uses Unicode White_Space for \s. Go's \s only
// covers ASCII. Use the same delimiters here and in the overlap scan.
const (
	spaceChars = `\p{Z}\t-\r\x{85}`
	space      = `[` + spaceChars + `]`
	nonSpace   = `[^` + spaceChars + `]`
	auth       = `\bauthorization` + space + `*[:=]` + space + `*(?:(?:bearer|basic|token)` + space + `+)*`
	flags      = `token|password|passwd|secret[_-]?key|api[_-]?key|access[_-]?key`
	names      = flags + `|pwd|secret`
	envKeys    = `(?-i:[A-Z0-9]_(?:PASS(?:PHRASE)?|KEY|PAT))`
	named      = `(?:` + names + `)` + space + `*[:=]` + space + `*(?:bearer` + space + `+)?`
	flag       = `(?:^|` + space + `)--(?:` + flags + `)` + space + `+(?:bearer` + space + `+)?`
	bearer     = `bearer` + space + `+`
	token      = `[A-Za-z0-9._-]+`
)

var prefixes = regexp.MustCompile(`(?i)(` + auth + "|" + named + `)` + nonSpace + `|(` + bearer + `)` + token + `|(` + flag + `)[^` + spaceChars + `:=]`)

type maskRule struct {
	pattern *regexp.Regexp
	replace string
}

func mask(pattern, replace string) maskRule { return maskRule{regexp.MustCompile(pattern), replace} }
func jsonMask(keys string) maskRule {
	return mask(`(?i)("[^"\\\n]*(?:authorization|`+keys+`)"`+space+`*:`+space+`*")(?:[^"\\\n]|\\.)+"`, "${1}[REDACTED]\"")
}

var credentials = []maskRule{
	mask(`(?i)\b([a-z][a-z0-9+.-]*://)[^`+spaceChars+`/?#@]*:[^`+spaceChars+`/?#@]*@`, "${1}[REDACTED]@"),
	mask("(?i)("+auth+`)`+nonSpace+`+`, "${1}[REDACTED]"),
	mask("(?i)("+named+`)`+nonSpace+`+`, "${1}[REDACTED]"),
	mask("(?i)("+bearer+")"+token, "${1}[REDACTED]"),
	mask("(?i)("+flag+`)[^`+spaceChars+`:=]`+nonSpace+`*`, "${1}[REDACTED]"),
	mask(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`, "[REDACTED]"),
	mask(`\b(?:gh[oprsu]_|github_pat_|sk-)[A-Za-z0-9_-]{12,}\b`, "[REDACTED]"),
	mask(`AKIA[0-9A-Z]{16}`, "[REDACTED]"),
	jsonMask(names),
	mask("(?i)("+envKeys+space+`*[:=]`+space+`*(?:bearer`+space+`+)?)`+nonSpace+`+`, "${1}[REDACTED]"),
	jsonMask(names + "|" + envKeys),
}

// A value may consume the next key (e.g. "pwd=password: value"). Find
// overlapping keys before replacements so that the trailing value stays masked.
type keyMatch struct{ start, rank, key, stop, end int }

func chained(text string) string {
	var found []keyMatch
	end := 0
	for offset := 0; offset < len(text); {
		m := prefixes.FindStringSubmatchIndex(text[offset:])
		if m == nil {
			break
		}
		rank := 0
		for m[2+2*rank] < 0 {
			rank++
		}
		start, key := offset+m[0], offset+m[3+2*rank]
		if key >= end {
			end = len(text)
			if i := strings.IndexFunc(text[key:], unicode.IsSpace); i >= 0 {
				end = key + i
			}
		}
		stop := end
		if rank == 1 {
			stop = offset + m[1]
		}
		found = append(found, keyMatch{start, rank, key, stop, end})
		_, size := utf8.DecodeRuneInString(text[start:])
		offset = start + size
	}
	var result strings.Builder
	var consumed [3]int
	copied := 0
	for i, f := range found {
		hide := f.start < consumed[f.rank] && f.key > consumed[f.rank]
		if hide {
			listed := consumed
			for _, next := range found[i+1:] {
				if next.start >= f.end {
					break
				}
				if next.start >= listed[next.rank] {
					if next.key > f.key {
						hide = false
						break
					}
					for j := next.rank; j < len(listed); j++ {
						listed[j] = max(listed[j], next.stop)
					}
				}
			}
		}
		if hide && f.key >= copied {
			result.WriteString(text[copied:f.key])
			result.WriteString("[REDACTED]")
			copied = f.end
			f.rank, f.stop = 0, f.end
		}
		for j := f.rank; j < len(consumed); j++ {
			consumed[j] = max(consumed[j], f.stop)
		}
	}
	result.WriteString(text[copied:])
	return result.String()
}

func Redact(text string) string {
	text = chained(text)
	for _, r := range credentials {
		text = r.pattern.ReplaceAllString(text, r.replace)
	}
	return text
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
