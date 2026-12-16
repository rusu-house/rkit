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

var hereDoc = regexp.MustCompile(`^<<(-?)[ \t]*(['"]?)\\?([A-Za-z0-9_.-]+)`)

// Commands inside double-quoted substitutions still run. Here-document
// bodies and single-quoted examples are data, not additional commands.
func shellParts(cmd string) (string, []string) {
	type document struct {
		end  string
		tabs bool
	}
	var docs []document
	var subs []string
	var text strings.Builder
	var quote byte
	start := 0
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			}
		case c == '\\':
			i++
		case quote == '"' && strings.HasPrefix(cmd[i:], "$("):
			begin := i + 2
			i = begin
			for depth := 1; i < len(cmd); i++ {
				switch cmd[i] {
				case '(':
					depth++
				case ')':
					depth--
				}
				if depth == 0 {
					break
				}
			}
			subs = append(subs, cmd[begin:i])
		case c == quote:
			quote = 0
		case quote != 0:
		case c == '\'' || c == '"':
			quote = c
		case c == '<':
			if match := hereDoc.FindStringSubmatch(cmd[i:]); match != nil && strings.HasPrefix(cmd[i+len(match[0]):], match[2]) {
				docs = append(docs, document{match[3], match[1] == "-"})
				i += len(match[0]) + len(match[2]) - 1
			}
		case c == '\n' && len(docs) > 0:
			text.WriteString(cmd[start : i+1])
			start = i + 1
			for _, doc := range docs {
				for start < len(cmd) {
					line, _, _ := strings.Cut(cmd[start:], "\n")
					start = min(start+len(line)+1, len(cmd))
					if doc.tabs {
						line = strings.TrimLeft(line, "\t")
					}
					if line == doc.end {
						break
					}
				}
			}
			i = start - 1
			docs = nil
		}
	}
	if start == 0 {
		return cmd, subs
	}
	text.WriteString(cmd[start:])
	return text.String(), subs
}

func Segments(cmd string, rough bool) [][]string {
	ops := "();<>|&\n"
	var subs []string
	if rough {
		ops = ";|&\n"
	} else {
		cmd, subs = shellParts(cmd)
	}
	tokens, ok := lex(cmd, ops)
	if !ok && !rough {
		return nil
	}
	var out [][]string
	var words []string
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		if !t.op {
			if rough || len(words) > 0 || !Assignment(t.word) {
				words = append(words, t.word)
			}
			continue
		}
		if !rough && strings.ContainsAny(t.word, "<>") {
			if i+1 < len(tokens) && !tokens[i+1].op {
				i++
			}
			continue
		}
		if len(words) > 0 {
			out = append(out, words)
			words = nil
		}
	}
	if len(words) > 0 {
		out = append(out, words)
	}
	for _, sub := range subs {
		out = append(out, Segments(sub, false)...)
	}
	return out
}

func CreatesPR(cmd string) bool {
	for _, words := range Segments(cmd, false) {
		if !strings.EqualFold(filepath.Base(words[0]), "gh") {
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
