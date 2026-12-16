package hooks

import (
	"cmp"
	"path/filepath"
	"regexp"
	"rkit/internal/core"
	"rkit/internal/shell"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

func clipTail(text string, n int) string { r := []rune(text); return string(r[max(0, len(r)-n):]) }
func correction(prompt string) string {
	text := strings.TrimSpace(prompt)
	if text == "" || utf8.RuneCountInString(text) >= 400 || mechanical.MatchString(text) {
		return ""
	}
	line, _, _ := strings.Cut(text, "\n")
	head := core.Clip(strings.TrimSuffix(line, "\r"), 200)
	question := differenceQuestion.MatchString(head)
	for _, rule := range corrections {
		for _, m := range rule.pattern.FindAllStringIndex(head, -1) {
			found := head[m[0]:m[1]]
			if found == "戻して" {
				rest := head[m[1]:]
				if strings.HasPrefix(rest, "ある") || strings.HasPrefix(rest, "お") || strings.HasPrefix(rest, "も") {
					continue
				}
			}
			if question && rule.category == "negation" && strings.Contains(found, "違") && !strings.HasPrefix(rule.pattern.String(), "^") {
				break
			}
			return rule.category
		}
	}
	return ""
}
func failure(command, output string) (string, string) {
	if m := missing.FindStringSubmatch(output); m != nil {
		for _, s := range m[1:] {
			if s != "" {
				return "missing-command", s
			}
		}
	}
	if failureEvidence.MatchString(output) {
		return category(command, 0), ""
	}
	return "", ""
}
func category(command string, depth int) string {
	if depth > 3 {
		return ""
	}
	for _, words := range shell.Segments(command, true) {
		if c := classify(words, depth); c != "" {
			return c
		}
	}
	return ""
}
func script(name string) string {
	s := strings.ToLower(name)
	switch {
	case strings.Contains(s, "test") || strings.Contains(s, "spec") || strings.HasPrefix(s, "e2e"):
		return "test"
	case strings.Contains(s, "type") || s == "tsc":
		return "typecheck"
	case strings.Contains(s, "lint") || s == "check" || s == "fmt:check" || s == "format:check":
		return "lint"
	case strings.Contains(s, "build"):
		return "build"
	}
	return ""
}
func verb(s string) string {
	switch strings.ToLower(s) {
	case "test", "tests", "spec", "specs":
		return "test"
	case "check", "lint":
		return "lint"
	case "typecheck", "type-check":
		return "typecheck"
	}
	return ""
}
func program(s string) string {
	if strings.Contains(s, ":") {
		return s
	}
	return filepath.Base(s)
}
func first(args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return ""
}
func optionValue(s string) bool {
	if strings.HasPrefix(s, "-") || shell.Assignment(s) {
		return true
	}
	_, err := strconv.ParseFloat(strings.TrimRight(s, "smhd"), 64)
	return err == nil
}

var python = regexp.MustCompile(`^python(?:3(?:\.[0-9]+)?)?$`)
var checkScript = regexp.MustCompile(`(^|[-_/])(check|lint)([-_.]|$)`)
var runnerWord = regexp.MustCompile(`^[a-zA-Z][\w:.-]*$`)

var fixedKinds = []struct {
	kind     string
	programs []string
}{{"test", testProgs}, {"typecheck", typeProgs}, {"lint", lintProgs}, {"build", buildProgs}}

func classify(words []string, depth int) string {
	words = unwrap(words)
	if len(words) == 0 {
		return ""
	}
	p, args := program(words[0]), words[1:]
	for _, fixed := range fixedKinds {
		if slices.Contains(fixed.programs, p) {
			return fixed.kind
		}
	}
	if kind, known := toolKind(p, args); known {
		return kind
	}
	if !slices.Contains(notRunners, p) {
		if kind := subcommandKind(args); kind != "" {
			return kind
		}
	}
	if depth < 3 && slices.Contains(nesting, p) {
		return nestedKind(args, depth)
	}
	return ""
}

// unwrap removes everything before the program that does the work. It returns
// nil when the command only prints information.
func unwrap(words []string) []string {
	for len(words) > 0 {
		p, args := program(words[0]), words[1:]
		sub := first(args)
		switch {
		case shell.Assignment(words[0]) || slices.Contains(keywords, words[0]):
			words = args
		case slices.Contains(wrappers, p):
			if p == "command" && (sub == "-v" || sub == "-V") {
				return nil
			}
			words = skipOptions(args, wrapperValues[p], optionValue)
		case runners[p+" "+sub]:
			words = args[1:]
		case slices.Contains(singleRunners, p):
			words = slices.DeleteFunc(slices.Clone(args), func(w string) bool { return w == "--yes" || w == "-y" || w == "--no-install" })
		case slices.Contains(infoFlags, sub) && !slices.Contains(nesting, p):
			return nil
		case python.MatchString(p) && sub == "-m" && first(args[1:]) != "unittest":
			words = args[1:]
		case p == "yarn":
			args = packageArgs(p, args)
			if first(args) != "workspace" || len(args) < 3 {
				return words
			}
			words = append([]string{p}, args[2:]...)
		default:
			return words
		}
	}
	return nil
}

func skipOptions(args, withValue []string, skip func(string) bool) []string {
	for len(args) > 0 && skip(args[0]) {
		if slices.Contains(withValue, args[0]) && len(args) > 1 {
			args = args[1:]
		}
		args = args[1:]
	}
	return args
}

func packageArgs(manager string, args []string) []string {
	withValue := pmValueOpts
	if manager == "pnpm" {
		withValue = slices.DeleteFunc(slices.Clone(withValue), func(o string) bool { return o == "-w" })
	}
	return skipOptions(args, withValue, func(word string) bool { return strings.HasPrefix(word, "-") })
}

// toolKind reports whether the program has its own rules, even when the
// command is not a check.
func toolKind(p string, args []string) (string, bool) {
	sub := first(args)
	when := func(ok bool, kind string) (string, bool) {
		if ok {
			return kind, true
		}
		return "", true
	}
	if python.MatchString(p) {
		switch {
		case sub == "-m":
			return "test", true
		case sub == "" || strings.HasPrefix(sub, "-"):
			return "", true
		case testScript.MatchString(sub):
			return "test", true
		}
		return verb(first(args[1:])), true
	}
	switch p {
	case "prettier":
		return when(slices.Contains(args, "--check"), "lint")
	case "go":
		return map[string]string{"test": "test", "vet": "typecheck", "build": "build"}[sub], true
	case "cargo":
		return map[string]string{"test": "test", "clippy": "lint", "check": "typecheck", "build": "build"}[sub], true
	case "node":
		return when(slices.Contains(args, "--test"), "test")
	case "playwright", "cypress":
		return when(sub == "test" || sub == "run", "test")
	case "npm", "pnpm", "yarn", "bun":
		return packageKind(p, packageArgs(p, args)), true
	case "make", "gmake", "just", "task":
		return makeKind(p, args), true
	case "bash", "sh", "zsh":
		if !strings.HasPrefix(sub, "-") && (testScript.MatchString(sub) || checkScript.MatchString(sub)) {
			return cmp.Or(script(program(sub)), "test"), true
		}
	}
	return "", false
}

func packageKind(manager string, args []string) string {
	sub := first(args)
	switch {
	case sub == "run" || sub == "run-script":
		for _, word := range args[1:] {
			if !strings.HasPrefix(word, "-") {
				return script(word)
			}
		}
	case sub == "test" || sub == "t":
		return "test"
	case manager != "npm" && !slices.Contains(strings.Fields("install i add remove why audit outdated list ls info view"), sub):
		return script(sub)
	}
	return ""
}

func makeKind(p string, args []string) string {
	for len(args) > 0 {
		word := args[0]
		args = args[1:]
		_, err := strconv.ParseUint(first(args), 10, 32)
		if slices.Contains(makeValueOpts, word) || slices.Contains(makeOptionalValue, word) && err == nil {
			if len(args) > 0 {
				args = args[1:]
			}
			continue
		}
		if !strings.HasPrefix(word, "-") && !strings.Contains(word, "=") {
			return script(word)
		}
	}
	if p == "make" || p == "gmake" {
		return "build"
	}
	return ""
}

// subcommandKind reads the first two words of an unfamiliar program.
func subcommandKind(args []string) string {
	seen := 0
	for _, word := range args {
		if strings.HasPrefix(word, "-") {
			continue
		}
		if kind := verb(word); kind != "" {
			return kind
		}
		if seen == 1 || !runnerWord.MatchString(word) {
			break
		}
		seen++
	}
	return ""
}

func nestedKind(args []string, depth int) string {
	for i, word := range args {
		kind := ""
		image := strings.Contains(word, ":") && strings.Contains(word, "/")
		if strings.Contains(word, " ") {
			kind = category(word, depth+1)
		} else if !strings.HasPrefix(word, "-") && !strings.Contains(word, "=") && !image && !slices.Contains(nesting, program(word)) {
			kind = classify(args[i:], depth+1)
		}
		if kind != "" {
			return kind
		}
	}
	return ""
}
