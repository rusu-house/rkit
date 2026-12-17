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

// opening names the quote that starts at i. A $ stands for $'...', where a
// backslash escapes.
func opening(cmd string, i int) byte {
	if cmd[i] == '\'' && i > 0 && cmd[i-1] == '$' {
		return '$'
	}
	return cmd[i]
}

func closes(quote, c byte) bool { return quote == c || quote == '$' && c == '\'' }

func lex(cmd string, operators string) ([]token, bool) {
	var out []token
	var word strings.Builder
	var quote byte
	started, quoted := false, false
	flush := func() {
		if started {
			out = append(out, token{word.String(), false})
		}
		word.Reset()
		started, quoted = false, false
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
			started, quoted = true, true
		case c == '\'' || c == '"':
			if quote == 0 {
				quote = opening(cmd, i)
			} else if closes(quote, c) {
				quote = 0
			} else {
				word.WriteByte(c)
			}
			started, quoted = true, true
		case quote == 0 && strings.ContainsRune(operators, rune(c)):
			// The number in 2>file is not a word.
			if (c == '<' || c == '>') && !quoted && strings.Trim(word.String(), "0123456789") == "" {
				started = false
			}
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

// shellParts separates substitutions and here-documents from the rest of a
// script and drops comments. Substitutions in double quotes still run.
func shellParts(cmd string) (rest string, subs, bodies []string) {
	type document struct {
		end  string
		tabs bool
	}
	var docs []document
	var text strings.Builder
	var quote byte
	start := 0
	// take replaces a substitution with $_, as an unknown value. If its end was not found, it also
	// stays, because the end may have been misread. It holds all the later ones,
	// so they are not taken again here.
	unclosed := false
	take := func(open, begin, end int) int {
		if end >= len(cmd) {
			unclosed = true
			subs = append(subs, cmd[begin:])
			return begin - 1
		}
		subs = append(subs, cmd[begin:end])
		text.WriteString(cmd[start:open] + "$_")
		start = end + 1
		return end
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			}
		case c == '\\':
			i++
		case quote != '$' && !unclosed && strings.HasPrefix(cmd[i:], "$("):
			open, begin := i, i+2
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
			i = take(open, begin, i)
		case c == '`' && quote != '$' && !unclosed:
			open, begin := i, i+1
			for i = begin; i < len(cmd) && cmd[i] != '`'; i++ {
				if cmd[i] == '\\' {
					i++
				}
			}
			i = take(open, begin, i)
		case closes(quote, c):
			quote = 0
		case quote != 0:
		case c == '\'' || c == '"':
			quote = opening(cmd, i)
		case c == '#' && (i == 0 || strings.IndexByte(" \t\n;&|(", cmd[i-1]) >= 0):
			text.WriteString(cmd[start:i])
			line, _, _ := strings.Cut(cmd[i:], "\n")
			start = i + len(line)
			i = start - 1
		case c == '<':
			if match := hereDoc.FindStringSubmatch(cmd[i:]); match != nil && strings.HasPrefix(cmd[i+len(match[0]):], match[2]) {
				docs = append(docs, document{match[3], match[1] == "-"})
				i += len(match[0]) + len(match[2]) - 1
			}
		case c == '\n' && len(docs) > 0:
			text.WriteString(cmd[start : i+1])
			start = i + 1
			for _, doc := range docs {
				begin, end := start, len(cmd)
				for start < len(cmd) {
					from := start
					line, _, _ := strings.Cut(cmd[start:], "\n")
					start = min(start+len(line)+1, len(cmd))
					if doc.tabs {
						line = strings.TrimLeft(line, "\t")
					}
					if line == doc.end {
						end = from
						break
					}
				}
				bodies = append(bodies, cmd[begin:end])
			}
			i = start - 1
			docs = nil
		}
	}
	text.WriteString(cmd[start:])
	return text.String(), subs, bodies
}

// Commands returns the words of each command in a script, also of those inside
// substitutions and here-documents.
func Commands(script string) [][]string {
	text, subs, bodies := shellParts(strings.TrimSuffix(script, "\\"))
	tokens, ok := lex(text, "();<>|&\n")
	var out [][]string
	if lines := strings.Split(text, "\n"); !ok && len(lines) > 1 {
		// Part of this is not shell. Its quotes must not hide the other lines.
		for _, line := range lines {
			out = append(out, Commands(line)...)
		}
	} else {
		out = split(tokens, false)
	}
	for _, inner := range append(subs, bodies...) {
		out = append(out, Commands(inner)...)
	}
	return out
}

func Segments(cmd string, rough bool) [][]string {
	ops := "();<>|&\n"
	var subs []string
	if rough {
		ops = ";|&\n"
	} else {
		cmd, subs, _ = shellParts(cmd)
	}
	tokens, ok := lex(cmd, ops)
	if !ok && !rough {
		return nil
	}
	out := split(tokens, rough)
	for _, sub := range subs {
		out = append(out, Segments(sub, false)...)
	}
	return out
}

func split(tokens []token, rough bool) [][]string {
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
