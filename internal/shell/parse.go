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

func (doc document) ends(line string) bool {
	if doc.tabs {
		line = strings.TrimLeft(line, "\t")
	}
	return line == doc.end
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

// A subshell shares the input cursor, but builds its own words and commands.
type scriptBuilder struct {
	out        []Command
	current    Command
	docs       []document // collected until the next newline, even across commands
	word       strings.Builder
	started    bool // quoted words can be empty
	quoted     bool
	redirected bool // the next word is a redirection target
}

func (b *scriptBuilder) finishWord() {
	if b.started {
		if !b.redirected {
			b.current.Words = append(b.current.Words, b.word.String())
		}
		b.redirected = false
	}
	b.word.Reset()
	b.started, b.quoted = false, false
}

func (b *scriptBuilder) finishCommand() {
	b.finishWord()
	b.redirected = false
	if len(b.current.Words)+len(b.current.Inner) > 0 {
		b.out = append(b.out, b.current)
		b.current = Command{}
	}
}

// redirect consumes the operator and any here-document delimiter.
func (b *scriptBuilder) redirect(rest string) int {
	// An unquoted number in 2>file is a file descriptor. &> takes no number.
	if rest[0] != '&' && !b.quoted && strings.Trim(b.word.String(), "0123456789") == "" {
		b.started = false
	}
	b.finishWord()
	if m := hereDoc.FindStringSubmatch(rest); m != nil {
		b.docs = append(b.docs, document{m[2] + m[3] + m[4], m[1] == "-"})
		return len(m[0])
	}
	b.redirected = true
	return len(redirection.FindString(rest))
}

// script reads up to end, or to the end of the text.
func (p *parser) script(end byte) []Command {
	var b scriptBuilder
	for ; p.i < len(p.text); p.i++ {
		c, rest := p.text[p.i], p.text[p.i:]
		switch {
		case c == '\\':
			p.i++
			if p.i < len(p.text) && writeEscape(&b.word, p.text[p.i], false) {
				b.started, b.quoted = true, true
			}
		case c == '\'':
			p.single(&b.word, p.i > 0 && p.text[p.i-1] == '$')
			b.started, b.quoted = true, true
		case c == '"':
			p.double(&b)
			b.started, b.quoted = true, true
		case end != 0 && c == end:
			b.finishCommand()
			return b.out
		case c == '`' || strings.HasPrefix(rest, "$(") || strings.HasPrefix(rest, "<(") || strings.HasPrefix(rest, ">("):
			p.substitution(&b)
			b.started, b.quoted = true, true
		case c == '<' || c == '>' || strings.HasPrefix(rest, "&>"):
			p.i += b.redirect(rest) - 1
		case c == '#' && !b.started:
			line, _, _ := strings.Cut(rest, "\n")
			p.i += len(line) - 1
		case c == '(':
			b.finishCommand()
			p.i++
			b.out = append(b.out, Command{Inner: [][]Command{p.script(')')}})
		case strings.IndexByte(");&|", c) >= 0:
			b.finishCommand()
		case c == '\n':
			b.finishCommand()
			if bodies := p.bodies(b.docs); len(bodies) > 0 {
				b.out = append(b.out, Command{Bodies: bodies})
			}
			b.docs = nil
		case strings.IndexByte(" \t\r\v\f", c) >= 0:
			b.finishWord()
		default:
			b.word.WriteByte(c)
			b.started = true
		}
	}
	b.finishCommand()
	return b.out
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

func (p *parser) double(b *scriptBuilder) {
	begin := p.i
	for p.i++; p.i < len(p.text); p.i++ {
		c := p.text[p.i]
		switch {
		case c == '"':
			return
		case c == '\\' && p.i+1 < len(p.text):
			p.i++
			writeEscape(&b.word, p.text[p.i], true)
		case c == '`' || strings.HasPrefix(p.text[p.i:], "$("):
			p.substitution(b)
		default:
			b.word.WriteByte(c)
		}
	}
	p.open = begin
}

func (p *parser) substitution(b *scriptBuilder) {
	end := byte(')')
	if p.text[p.i] == '`' {
		end = '`'
	} else {
		p.i++
	}
	p.i++
	b.current.Inner = append(b.current.Inner, p.script(end))
	b.word.WriteString("$_")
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
			if doc.ends(line) {
				out = append(out, Parse(p.text[begin:from]))
				p.i = next - 1
				break
			}
			from = next
		}
	}
	return out
}
