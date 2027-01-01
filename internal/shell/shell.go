// Package shell reads commands that an agent is about to run and quotes words
// for commands shown to one.
package shell

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var assignment = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*=`)

func Assignment(s string) bool { return assignment.MatchString(s) }

type token struct {
	word string
	op   bool
}

// A line continuation contributes no bytes and does not start a word.
// Double quotes remove a backslash only before a few special characters.
func writeEscape(word *strings.Builder, next byte, doubleQuoted bool) bool {
	if next == '\n' {
		return false
	}
	if doubleQuoted && strings.IndexByte("\\\"`$", next) < 0 {
		word.WriteByte('\\')
	}
	word.WriteByte(next)
	return true
}

func lex(cmd string, operators string) ([]token, bool) {
	var out []token
	var word strings.Builder
	var quote byte
	started := false
	flush := func() {
		if started {
			out = append(out, token{word.String(), false})
			word.Reset()
			started = false
		}
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case c == '\\' && quote != '\'':
			i++
			if i == len(cmd) {
				return nil, false
			}
			if writeEscape(&word, cmd[i], quote == '"') {
				started = true
			}
		case c == '\'' || c == '"':
			switch quote {
			case 0:
				quote = c
			case c:
				quote = 0
			default:
				word.WriteByte(c)
			}
			started = true
		case quote == 0 && strings.ContainsRune(operators, rune(c)):
			flush()
			op := string(c)
			for _, prefix := range []string{";;&", "<<<", "&>>", "&&", "||", ";;", ";&", "|&", "<<", ">>", "<&", ">&", "<>", ">|", "&>"} {
				if strings.HasPrefix(cmd[i:], prefix) {
					op = prefix
					i += len(op) - 1
					break
				}
			}
			out = append(out, token{op, true})
		case quote == 0 && strings.ContainsRune(" \t\r\n\v\f", rune(c)):
			flush()
		default:
			word.WriteByte(c)
			started = true
		}
	}
	flush()
	return out, quote == 0
}

func Words(cmd string) ([]string, bool) {
	tokens, ok := lex(cmd, "")
	var words []string
	for _, t := range tokens {
		words = append(words, t.word)
	}
	return words, ok
}

func Foreground(cmd string) []string {
	tokens, ok := lex(cmd, "();<>|&\n")
	if !ok {
		return nil
	}
	for len(tokens) > 3 && tokens[0].word == "cd" && tokens[2].op && tokens[2].word == "&&" {
		tokens = tokens[3:]
	}
	var words []string
	for _, t := range tokens {
		if t.op {
			return nil
		}
		if len(words) == 0 && Assignment(t.word) {
			continue
		}
		words = append(words, t.word)
	}
	return words
}

// Segments splits on separators only. It also reads text that is not valid shell.
func Segments(cmd string) [][]string {
	tokens, _ := lex(cmd, ";|&\n")
	var out [][]string
	var words []string
	for _, t := range append(tokens, token{op: true}) {
		if !t.op {
			words = append(words, t.word)
		} else if len(words) > 0 {
			out = append(out, words)
			words = nil
		}
	}
	return out
}

func CreatesPR(cmd string) bool { return createsPR(Parse(cmd)) }

func createsPR(script []Command) bool {
	for _, command := range script {
		if slices.ContainsFunc(command.Inner, createsPR) || isPRCreate(command.argv()) {
			return true
		}
	}
	return false
}

func isPRCreate(words []string) bool {
	if len(words) == 0 || !strings.EqualFold(filepath.Base(words[0]), "gh") {
		return false
	}
	words = words[1:]
	for len(words) > 0 && strings.HasPrefix(words[0], "-") {
		opt := words[0]
		words = words[1:]
		if opt == "--repo" || opt == "-R" {
			if len(words) == 0 {
				return false
			}
			words = words[1:]
		} else if !strings.HasPrefix(opt, "--repo=") && !strings.HasPrefix(opt, "-R") {
			return false
		}
	}
	return len(words) >= 2 && words[0] == "pr" && (words[1] == "create" || words[1] == "new")
}

// Quote protects a word from expansion in interactive shells too.
func Quote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\r\n|&;<>()[]{}$!`\\\"'*?#~=%") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
