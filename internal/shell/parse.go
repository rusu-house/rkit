package shell

import (
	"regexp"
	"strings"
)

// Command is a simple command, or a subshell if it has no words. In a word, $_
// stands for the output of a substitution.
type Command struct {
	Words  []string
	Inner  [][]Command // subshells and substitutions
	Bodies [][]Command // here-documents
}

// argv skips environment assignments that precede the command name.
func (c Command) argv() []string {
	words := c.Words
	for len(words) > 0 && Assignment(words[0]) {
		words = words[1:]
	}
	return words
}

var hereDoc = regexp.MustCompile(`^<<(-?)[ \t]*(?:'([\w.-]+)'|"([\w.-]+)"|\\?([\w.-]+))`)
var redirection = regexp.MustCompile(`^(?:&>>?|<<<|[<>][<>&|]?)`)

type document struct {
	end  string
	tabs bool
}

type parser struct {
	text string
	i    int
	open int // where the outermost quote without an end begins, or -1
}

// Parse reads the commands of a script in the order they appear.
func Parse(script string) []Command {
	var out []Command
	for {
		p := parser{text: script, open: -1}
		out = append(out, p.script(0)...)
		if p.open < 0 {
			return out
		}
		// Part of this is not shell. Its quote must not hide what follows.
		script = script[p.open+1:]
	}
}

// script reads up to end, or to the end of the text.
func (p *parser) script(end byte) []Command {
	var out []Command
	var command Command
	var docs []document
	var word strings.Builder
	started, quoted, redirected := false, false, false
	flush := func() {
		if started {
			if !redirected {
				command.Words = append(command.Words, word.String())
			}
			redirected = false
		}
		word.Reset()
		started, quoted = false, false
	}
	finish := func() {
		flush()
		redirected = false
		if len(command.Words)+len(command.Inner) > 0 {
			out = append(out, command)
			command = Command{}
		}
	}
	for ; p.i < len(p.text); p.i++ {
		c, rest := p.text[p.i], p.text[p.i:]
		switch {
		case c == '\\':
			p.i++
			if p.i < len(p.text) && p.text[p.i] != '\n' {
				word.WriteByte(p.text[p.i])
				started, quoted = true, true
			}
		case c == '\'':
			p.single(&word, p.i > 0 && p.text[p.i-1] == '$')
			started, quoted = true, true
		case c == '"':
			p.double(&word, &command)
			started, quoted = true, true
		case end != 0 && c == end:
			finish()
			return out
		case c == '`' || strings.HasPrefix(rest, "$(") || strings.HasPrefix(rest, "<(") || strings.HasPrefix(rest, ">("):
			p.substitution(&word, &command)
			started, quoted = true, true
		case c == '<' || c == '>' || strings.HasPrefix(rest, "&>"):
			// The number in 2>file is not a word. &> takes no number.
			if c != '&' && !quoted && strings.Trim(word.String(), "0123456789") == "" {
				started = false
			}
			flush()
			if m := hereDoc.FindStringSubmatch(rest); m != nil {
				docs = append(docs, document{m[2] + m[3] + m[4], m[1] == "-"})
				p.i += len(m[0]) - 1
				break
			}
			redirected = true
			p.i += len(redirection.FindString(rest)) - 1
		case c == '#' && !started:
			line, _, _ := strings.Cut(rest, "\n")
			p.i += len(line) - 1
		case c == '(':
			finish()
			p.i++
			out = append(out, Command{Inner: [][]Command{p.script(')')}})
		case strings.IndexByte(");&|", c) >= 0:
			finish()
		case c == '\n':
			finish()
			if bodies := p.bodies(docs); len(bodies) > 0 {
				out = append(out, Command{Bodies: bodies})
			}
			docs = nil
		case strings.IndexByte(" \t\r\v\f", c) >= 0:
			flush()
		default:
			word.WriteByte(c)
			started = true
		}
	}
	finish()
	return out
}

func (p *parser) single(word *strings.Builder, escapes bool) {
	begin := p.i
	for p.i++; p.i < len(p.text); p.i++ {
		c := p.text[p.i]
		if c == '\'' {
			return
		}
		if escapes && c == '\\' && p.i+1 < len(p.text) {
			p.i++
			c = p.text[p.i]
		}
		word.WriteByte(c)
	}
	p.open = begin
}

func (p *parser) double(word *strings.Builder, command *Command) {
	begin := p.i
	for p.i++; p.i < len(p.text); p.i++ {
		c := p.text[p.i]
		switch {
		case c == '"':
			return
		case c == '\\' && p.i+1 < len(p.text):
			p.i++
			next := p.text[p.i]
			if next == '\n' {
				continue
			}
			if strings.IndexByte("\\\"`$", next) < 0 {
				word.WriteByte(c)
			}
			word.WriteByte(next)
		case c == '`' || strings.HasPrefix(p.text[p.i:], "$("):
			p.substitution(word, command)
		default:
			word.WriteByte(c)
		}
	}
	p.open = begin
}

func (p *parser) substitution(word *strings.Builder, command *Command) {
	end := byte(')')
	if p.text[p.i] == '`' {
		end = '`'
	} else {
		p.i++
	}
	p.i++
	command.Inner = append(command.Inner, p.script(end))
	word.WriteString("$_")
}

// bodies reads here-documents from the next line on. It leaves one without an
// end in the text.
func (p *parser) bodies(docs []document) [][]Command {
	var out [][]Command
	for _, doc := range docs {
		begin := min(p.i+1, len(p.text))
		for from := begin; from < len(p.text); {
			line, _, _ := strings.Cut(p.text[from:], "\n")
			next := min(from+len(line)+1, len(p.text))
			if doc.tabs {
				line = strings.TrimLeft(line, "\t")
			}
			if line == doc.end {
				out = append(out, Parse(p.text[begin:from]))
				p.i = next - 1
				break
			}
			from = next
		}
	}
	return out
}
