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
			next := cmd[i]
			if next == '\n' {
				continue
			}
			if quote == '"' && !strings.ContainsRune("\\\"`$", rune(next)) {
				word.WriteByte(c)
			}
			word.WriteByte(next)
			started = true
		case c == '\'' || c == '"':
			if quote == 0 {
				quote = c
			} else if quote == c {
				quote = 0
			} else {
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
		if slices.ContainsFunc(command.Inner, createsPR) {
			return true
		}
		words := command.Words
		for len(words) > 0 && Assignment(words[0]) {
			words = words[1:]
		}
		if len(words) == 0 || !strings.EqualFold(filepath.Base(words[0]), "gh") {
			continue
		}
		words = words[1:]
		for len(words) > 0 && strings.HasPrefix(words[0], "-") {
			opt := words[0]
			words = words[1:]
			if opt == "--repo" || opt == "-R" {
				if len(words) > 0 {
					words = words[1:]
				}
			} else if !strings.HasPrefix(opt, "--repo=") && !strings.HasPrefix(opt, "-R") {
				words = nil
			}
		}
		if len(words) >= 2 && words[0] == "pr" && slices.Contains([]string{"create", "new"}, words[1]) {
			return true
		}
	}
	return false
}

// Quote protects a word from expansion in interactive shells too.
func Quote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\r\n|&;<>()[]{}$!`\\\"'*?#~=%") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
