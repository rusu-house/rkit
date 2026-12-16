package check

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"rkit/internal/config"
)

type labeledPattern struct {
	*regexp.Regexp
	label string
}

// RE2 \s and \d only cover ASCII. Also match a copy of the line that holds
// full-width spaces and digits as their ASCII counterparts.
func (p labeledPattern) matches(line string) bool {
	return p.MatchString(line) || p.MatchString(halfWidth(line))
}

func halfWidth(line string) string {
	return strings.Map(func(c rune) rune {
		switch {
		case c < utf8.RuneSelf:
			return c
		case unicode.IsSpace(c):
			return ' '
		case unicode.IsDigit(c):
			return '0'
		}
		return c
	}, line)
}

type scanner struct {
	rules    []labeledPattern
	redact   bool
	findings []string
}

func strip(s string) string {
	return strings.TrimFunc(s, func(c rune) bool { return unicode.IsSpace(c) || c >= 0x1c && c <= 0x1f })
}

// Match the line numbers in the original pattern files, including CRLF and
// Unicode line breaks. A final newline does not start a new line.
func lines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	var rows []string
	start := 0
	for i, c := range text {
		switch c {
		case '\n', '\r', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
			rows = append(rows, text[start:i])
			start = i + utf8.RuneLen(c)
		}
	}
	if start < len(text) {
		rows = append(rows, text[start:])
	}
	return rows
}

var objectID = regexp.MustCompile("(?i)[0-9a-f]{64}|[0-9a-f]{40}")

func word(c rune) bool {
	return c == '_' || c == '\u200c' || c == '\u200d' || unicode.IsLetter(c) || unicode.IsMark(c) || unicode.IsDigit(c) || unicode.Is(unicode.Nl, c) || unicode.Is(unicode.Pc, c)
}

func maskIDs(line string) string {
	start := 0
	var b strings.Builder
	for _, m := range objectID.FindAllStringIndex(line, -1) {
		before, _ := utf8.DecodeLastRuneInString(line[:m[0]])
		after, _ := utf8.DecodeRuneInString(line[m[1]:])
		if word(before) || word(after) {
			continue
		}
		b.WriteString(line[start:m[0]])
		b.WriteByte(0)
		start = m[1]
	}
	if start == 0 {
		return line
	}
	b.WriteString(line[start:])
	return b.String()
}

func (s *scanner) scan(text, location string) {
	for i, line := range lines(text) {
		masked := maskIDs(line)
		for _, rule := range s.rules {
			if rule.matches(masked) {
				finding := fmt.Sprintf("%s:%d: %s", location, i+1, rule.label)
				if !s.redact {
					finding += fmt.Sprintf(" — %.100s", strip(line))
				}
				s.findings = append(s.findings, finding)
			}
		}
	}
}

func configuredPatterns() string {
	return filepath.Join(filepath.Dir(config.Pointer()), "internal-patterns.txt")
}

func sourcePath(path string) string {
	var parts []string
	for _, part := range strings.Split(path, "/") {
		if part != "" && part != "." {
			parts = append(parts, part)
		}
	}
	// Keep '..' intact so that symlink traversal still follows the given path.
	if filepath.IsAbs(path) {
		return "/" + strings.Join(parts, "/")
	}
	return strings.Join(parts, "/")
}

func patternSource(root string) string {
	common, _ := gitText(root, "rev-parse", "--path-format=absolute", "--git-common-dir")
	main := root
	if common = strip(common); common != "" {
		main = filepath.Dir(common)
	}
	for _, path := range []string{
		sourcePath(os.Getenv("RKIT_INTERNAL_PATTERNS")),
		filepath.Join(root, "internal-patterns.local.txt"),
		filepath.Join(main, "internal-patterns.local.txt"),
		configuredPatterns(),
	} {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

// RE2 accepts \< and \> as literals and only finds \b next to ASCII, so these
// rules would pass every scan without matching.
var deadBoundary = regexp.MustCompile(`\\[<>]|\\[bB][^\x00-\x7f]|[^\x00-\x7f]\\[bB]`)

func loadRules(path string) ([]labeledPattern, error) {
	if path == "" {
		return nil, nil
	}
	text, reason := readText(path)
	if reason != "" {
		return nil, fmt.Errorf("%s: %s", path, reason)
	}
	var rules []labeledPattern
	for i, row := range lines(text) {
		row = strip(row)
		if row == "" || strings.HasPrefix(row, "#") {
			continue
		}
		expr, label, _ := strings.Cut(row, "\t")
		expr = strip(expr)
		if deadBoundary.MatchString(expr) {
			return nil, fmt.Errorf("%s:%d: word boundaries do not match next to non-ASCII text. Remove \\b, \\B, \\< or \\>", path, i+1)
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			// The compiler error would print the private pattern.
			return nil, fmt.Errorf("%s:%d: invalid regular expression", path, i+1)
		}
		if label = strip(label); label == "" {
			label = "private reference"
		}
		rules = append(rules, labeledPattern{re, label})
	}
	return rules, nil
}

func commitsIn(root, span string) (string, []string, error) {
	if span = strip(span); span == "" {
		upstream, err := gitText(root, "rev-parse", "--abbrev-ref", "@{upstream}")
		if err != nil || strip(upstream) == "" {
			return "", nil, nil
		}
		span = strip(upstream) + "..HEAD"
	}
	list, err := gitText(root, "rev-list", span)
	if err != nil {
		return "", nil, fmt.Errorf("Cannot resolve Git range %s", span)
	}
	return span, strings.Fields(list), nil
}

func (r *runner) internalRefs(span string) (outcome, error) {
	source := patternSource(r.root)
	rules, err := loadRules(source)
	if err != nil {
		return fail, err
	}
	redact := os.Getenv("CI") != ""
	strict := redact || os.Getenv("RKIT_STRICT_SCAN") == "1"
	span, commits, err := commitsIn(r.root, span)
	if err != nil {
		return fail, err
	}
	if len(rules) == 0 {
		r.print(r.out, "Missing patterns. Set RKIT_INTERNAL_PATTERNS or use %s. See examples/internal-patterns.txt.", configuredPatterns())
		if len(commits) > 0 {
			return fail, fmt.Errorf("Commits missing a pattern scan: %d.", len(commits))
		}
		r.print(r.out, "NOT-RUN: no patterns or commits to scan.")
	} else if span == "" {
		r.print(r.stderr, "NOT-RUN: cannot resolve history range. Set RKIT_SCAN_RANGE.")
	} else if len(commits) == 0 {
		r.print(r.stderr, "NOT-RUN: no commits in %s. History not checked.", span)
	}
	if strict && len(commits) == 0 {
		return fail, errors.New("Strict mode requires a complete scan.")
	}
	if len(rules) == 0 {
		return notRun, nil
	}
	s := scanner{rules: rules, redact: redact}
	if err := s.tree(r.root); err != nil {
		return fail, err
	}
	if err := s.history(r.root, commits); err != nil {
		return fail, err
	}
	if len(s.findings) > 0 {
		r.print(r.stderr, "Potential private references found.")
		for _, finding := range s.findings {
			r.print(r.stderr, "  %s", finding)
		}
		r.print(r.stderr, "\nReplace private references with public examples. Check affected commits and messages before publishing.")
		return fail, nil
	}
	result := pass
	what := fmt.Sprintf("range %s (%d commits)", span, len(commits))
	if len(commits) == 0 {
		result, what = notRun, "history not scanned (NOT-RUN)"
	}
	r.print(r.out, "No private references found (patterns: %d, source: %s).\n  Scanned worktree. History: %s.", len(rules), source, what)
	return result, nil
}
