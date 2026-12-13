package check

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

func (r *runner) document(file string) (string, error) {
	b, err := os.ReadFile(filepath.Join(r.root, file))
	if err != nil {
		return "", fmt.Errorf("%s: %w", file, err)
	}
	if !utf8.Valid(b) {
		return "", fmt.Errorf("%s: invalid UTF-8", file)
	}
	return string(b), nil
}

type mdLine struct {
	number         int
	text, language string
	fenced         bool
}

func textLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), "\n")
}

// Fence markers and their lengths must match. A shorter example fence
// embedded in a longer one is still code.
func markdown(text string) []mdLine {
	var fence, lang string
	var rows []mdLine
	for i, row := range textLines(text) {
		line := strings.TrimLeftFunc(row, unicode.IsSpace)
		if len(line) >= 3 && (line[0] == '\x60' || line[0] == '~') {
			rest := strings.TrimLeft(line, line[:1])
			n := len(line) - len(rest)
			if n >= 3 && fence == "" {
				fence = line[:n]
				if words := strings.Fields(rest); len(words) > 0 {
					lang = words[0]
				}
				continue
			}
			if fence != "" && strings.HasPrefix(line, fence) && strings.TrimSpace(rest) == "" {
				fence, lang = "", ""
				continue
			}
		}
		rows = append(rows, mdLine{i + 1, row, lang, fence != ""})
	}
	return rows
}

var (
	spanRE      = regexp.MustCompile("\x60\x60(.*?)\x60\x60|\x60([^\x60]*)\x60")
	linkRE      = regexp.MustCompile(`\]\(\s*<?([^)\s>]+)`)
	referenceRE = regexp.MustCompile(`^\s*\[[^\]^][^\]]*\]:\s*<?([^\s<>]+)`)
	htmlRE      = regexp.MustCompile(`<[A-Za-z][^>]*?\s(?:href|src)\s*=\s*["']([^"']+)["']`)
	headingRE   = regexp.MustCompile(`^#{1,6}\s+(.*?)(?:\s+#+)?\s*$`)
	linkTextRE  = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	emphasisRE  = regexp.MustCompile(`\*+|\b_+|_+\b`)
)

func links(line string) []string {
	prose := spanRE.ReplaceAllString(line, "")
	var out []string
	for _, query := range []struct {
		re   *regexp.Regexp
		text string
	}{{linkRE, prose}, {referenceRE, line}, {htmlRE, prose}} {
		for _, m := range query.re.FindAllStringSubmatch(query.text, -1) {
			out = append(out, m[1])
		}
	}
	return out
}

func codeSpans(line string) []string {
	var out []string
	for _, m := range spanRE.FindAllStringSubmatch(line, -1) {
		out = append(out, m[1]+m[2])
	}
	return out
}

func anchors(text string) map[string]bool {
	seen := map[string]int{}
	result := map[string]bool{}
	for _, line := range markdown(text) {
		if line.fenced {
			continue
		}
		m := headingRE.FindStringSubmatch(line.text)
		if m == nil {
			continue
		}
		title := linkTextRE.ReplaceAllString(m[1], "$1")
		var words strings.Builder
		start := 0
		for _, pair := range spanRE.FindAllStringIndex(title, -1) {
			words.WriteString(emphasisRE.ReplaceAllString(title[start:pair[0]], ""))
			words.WriteString(title[pair[0]:pair[1]])
			start = pair[1]
		}
		words.WriteString(emphasisRE.ReplaceAllString(title[start:], ""))
		slug := strings.Map(func(c rune) rune {
			switch {
			case c == ' ':
				return '-'
			case unicode.IsLetter(c) || unicode.IsNumber(c) || c == '-' || c == '_':
				return unicode.ToLower(c)
			}
			return -1
		}, words.String())
		i := seen[slug]
		seen[slug]++
		if i > 0 {
			slug += "-" + strconv.Itoa(i)
		}
		result[slug] = true
	}
	return result
}

// Local document paths use slash separators even when the OS does not.
func resolveLink(file, target string) (resolved string, local bool) {
	dest, _, _ := strings.Cut(target, "#")
	dest, _, _ = strings.Cut(dest, "?")
	if dest == "" || strings.Contains(target, "://") {
		return "", false
	}
	if strings.HasPrefix(dest, "/") {
		return dest, true
	}
	dir := path.Join(path.Dir(file), dest)
	if dir == "." {
		dir = ""
	}
	return dir, true
}
