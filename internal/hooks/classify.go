package hooks

import (
	"ai-harness/internal/agents"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

func clip(text string, n int) string     { r := []rune(text); return string(r[:min(n, len(r))]) }
func clipTail(text string, n int) string { r := []rune(text); return string(r[max(0, len(r)-n):]) }
func correction(prompt string) string {
	text := strings.TrimSpace(prompt)
	if text == "" || utf8.RuneCountInString(text) >= 400 || mechanical.MatchString(text) {
		return ""
	}
	line, _, _ := strings.Cut(text, "\n")
	head := clip(strings.TrimSuffix(line, "\r"), 200)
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
	for _, words := range agents.Segments(command, true) {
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
	if strings.HasPrefix(s, "-") || agents.Assignment(s) {
		return true
	}
	_, err := strconv.ParseFloat(strings.TrimRight(s, "smhd"), 64)
	return err == nil
}

var python = regexp.MustCompile(`^python(?:3(?:\.[0-9]+)?)?$`)
var checkScript = regexp.MustCompile(`(^|[-_/])(check|lint)([-_.]|$)`)
var runnerWord = regexp.MustCompile(`^[a-zA-Z][\w:.-]*$`)

func classify(words []string, depth int) string {
	for len(words) > 0 {
		p, args := program(words[0]), words[1:]
		sub := first(args)
		switch {
		case agents.Assignment(words[0]) || slices.Contains(keywords, words[0]):
			words = args
			continue
		case slices.Contains(wrappers, p):
			if p == "command" && (sub == "-v" || sub == "-V") {
				return ""
			}
			for len(args) > 0 && optionValue(args[0]) {
				take := 1
				if slices.Contains(wrapperValues[p], args[0]) && len(args) > 1 {
					take = 2
				}
				args = args[take:]
			}
			words = args
			continue
		case runners[p+" "+sub]:
			words = args[1:]
			continue
		case slices.Contains(singleRunners, p):
			words = slices.DeleteFunc(slices.Clone(args), func(w string) bool { return w == "--yes" || w == "-y" || w == "--no-install" })
			continue
		case slices.Contains(infoFlags, sub) && !slices.Contains(nesting, p):
			return ""
		case slices.Contains(testProgs, p):
			return "test"
		case slices.Contains(typeProgs, p):
			return "typecheck"
		case slices.Contains(lintProgs, p):
			return "lint"
		case slices.Contains(buildProgs, p):
			return "build"
		case python.MatchString(p):
			if sub == "-m" {
				words = args[1:]
				if first(words) == "unittest" {
					return "test"
				}
				continue
			}
			if sub == "" || strings.HasPrefix(sub, "-") {
				return ""
			}
			if testScript.MatchString(sub) {
				return "test"
			}
			return verb(first(args[1:]))
		}
		switch p {
		case "prettier":
			if slices.Contains(args, "--check") {
				return "lint"
			}
			return ""
		case "go":
			return map[string]string{"test": "test", "vet": "typecheck", "build": "build"}[sub]
		case "cargo":
			return map[string]string{"test": "test", "clippy": "lint", "check": "typecheck", "build": "build"}[sub]
		case "node":
			if slices.Contains(args, "--test") {
				return "test"
			}
			return ""
		case "playwright", "cypress":
			if sub == "test" || sub == "run" {
				return "test"
			}
			return ""
		case "npm", "pnpm", "yarn", "bun":
			for len(args) > 0 && strings.HasPrefix(args[0], "-") {
				take := 1
				if len(args) > 1 && slices.Contains(pmValueOpts, args[0]) && !(p == "pnpm" && args[0] == "-w") {
					take = 2
				}
				args = args[take:]
			}
			sub = first(args)
			if p == "yarn" && sub == "workspace" && len(args) >= 3 {
				words = append([]string{p}, args[2:]...)
				continue
			}
			if sub == "run" || sub == "run-script" {
				for _, w := range args[1:] {
					if !strings.HasPrefix(w, "-") {
						return script(w)
					}
				}
				return ""
			}
			if sub == "test" || sub == "t" {
				return "test"
			}
			if p != "npm" && !slices.Contains(strings.Fields("install i add remove why audit outdated list ls info view"), sub) {
				return script(sub)
			}
			return ""
		case "make", "gmake", "just", "task":
			for len(args) > 0 {
				w := args[0]
				args = args[1:]
				_, err := strconv.ParseUint(first(args), 10, 32)
				if slices.Contains(makeValueOpts, w) || slices.Contains(makeOptionalValue, w) && err == nil {
					if len(args) > 0 {
						args = args[1:]
					}
					continue
				}
				if !strings.HasPrefix(w, "-") && !strings.Contains(w, "=") {
					return script(w)
				}
			}
			if p == "make" || p == "gmake" {
				return "build"
			}
			return ""
		case "bash", "sh", "zsh":
			if !strings.HasPrefix(sub, "-") && (testScript.MatchString(sub) || checkScript.MatchString(sub)) {
				if c := script(program(sub)); c != "" {
					return c
				}
				return "test"
			}
		}
		if !slices.Contains(notRunners, p) {
			pos := 0
			for _, word := range args {
				if strings.HasPrefix(word, "-") {
					continue
				}
				if c := verb(word); c != "" {
					return c
				}
				if pos == 1 || !runnerWord.MatchString(word) {
					break
				}
				pos++
			}
		}
		if depth < 3 && slices.Contains(nesting, p) {
			for i, w := range args {
				var c string
				if strings.Contains(w, " ") {
					c = category(w, depth+1)
				} else if !strings.HasPrefix(w, "-") && !strings.Contains(w, "=") && !(strings.Contains(w, ":") && strings.Contains(w, "/")) && !slices.Contains(nesting, program(w)) {
					c = classify(args[i:], depth+1)
				}
				if c != "" {
					return c
				}
			}
		}
		break
	}
	return ""
}
