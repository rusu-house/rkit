package check

import (
	"regexp"
	"regexp/syntax"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Never include the pattern or a regexp parser error in diagnostics.
type pattern struct {
	re    *regexp.Regexp
	label string
	edges *syntax.Prog
}

func compile(expr string) (pattern, string) {
	text, reason := translate(expr)
	if reason == unreadable {
		return pattern{}, ""
	}
	if reason != "" {
		return pattern{}, reason
	}
	re, err := regexp.Compile(text)
	if err != nil {
		return pattern{}, ""
	}
	names := map[string]bool{}
	for _, name := range re.SubexpNames() {
		if name == "" {
			continue
		}
		if names[name] {
			return pattern{}, ""
		}
		names[name] = true
	}
	rule := pattern{re: re}
	if strings.Contains(text, `\b`) || strings.Contains(text, `\B`) {
		tree, err := syntax.Parse(text, syntax.Perl)
		if err != nil {
			return pattern{}, ""
		}
		rule.edges, err = syntax.Compile(tree.Simplify())
		if err != nil {
			return pattern{}, ""
		}
	}
	return rule, ""
}

func (p pattern) match(line string) bool {
	if p.edges == nil || len(line) == utf8.RuneCountInString(line) {
		return p.re.MatchString(line)
	}
	return matchUnicode(p.edges, line)
}

// Go's regexp word boundary only sees ASCII. Use the same parsed program
// with Unicode word boundaries for lines that contain non-ASCII characters.
func matchUnicode(prog *syntax.Prog, line string) bool {
	var current, next []uint32
	seen := make([]int, len(prog.Inst))
	prev := rune(-1)
	for pos := 1; ; pos++ {
		c, n := utf8.DecodeRuneInString(line)
		if n == 0 {
			c = -1
		}
		flags := syntax.EmptyOpContext(prev, c)
		flags &^= syntax.EmptyWordBoundary | syntax.EmptyNoWordBoundary
		if word(prev) != word(c) {
			flags |= syntax.EmptyWordBoundary
		} else {
			flags |= syntax.EmptyNoWordBoundary
		}
		current = append(current, uint32(prog.Start))
		for len(current) > 0 {
			pc := current[len(current)-1]
			current = current[:len(current)-1]
			if seen[pc] == pos {
				continue
			}
			seen[pc] = pos
			inst := &prog.Inst[pc]
			switch inst.Op {
			case syntax.InstAlt, syntax.InstAltMatch:
				current = append(current, inst.Out, inst.Arg)
			case syntax.InstNop, syntax.InstCapture:
				current = append(current, inst.Out)
			case syntax.InstEmptyWidth:
				if syntax.EmptyOp(inst.Arg)&^flags == 0 {
					current = append(current, inst.Out)
				}
			case syntax.InstMatch:
				return true
			case syntax.InstRune, syntax.InstRune1, syntax.InstRuneAny, syntax.InstRuneAnyNotNL:
				if c >= 0 && inst.MatchRune(c) {
					next = append(next, inst.Out)
				}
			}
		}
		if n == 0 {
			return false
		}
		prev, line = c, line[n:]
		current, next = next, current
	}
}

const (
	unreadable   = "unreadable"
	wordEdge     = "`\\<`, `\\>`, `\\b{…}`"
	unicodeClass = "`\\p`, `\\P`"
	bracedCode   = "`\\x{…}`, `\\u{…}`, `\\U{…}`"
	verbose      = "`(?x)`"
	rustFlag     = "`(?U)`, `(?R)`, `(?-u)`"
	lateFlag     = "misplaced or negated inline flags"
	groupName    = "group name is not an ASCII identifier"
)

var (
	nameRE   = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
	repeatRE = regexp.MustCompile(`^\{(?:[0-9]+|[0-9]*,[0-9]*)\}`)
	spacedRE = regexp.MustCompile(`^\{[,\s0-9]+}`)
	hexRE    = regexp.MustCompile(`^[[:xdigit:]]+$`)
)

const (
	wordSet  = `\pL\pM\p{Nd}\p{Nl}\p{Pc}\x{200c}\x{200d}`
	spaceSet = `\t-\r \x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}`
)

func escape(expr string, inClass bool) (string, int, string) {
	if len(expr) < 2 {
		return "", 0, unreadable
	}
	c := expr[1]
	braced := len(expr) > 2 && expr[2] == '{'
	switch c {
	case '<', '>':
		return "", 0, wordEdge
	case 'b':
		if braced {
			return "", 0, wordEdge
		}
	case 'p', 'P':
		return "", 0, unicodeClass
	case 'x', 'u', 'U':
		if braced {
			return "", 0, bracedCode
		}
		n := map[byte]int{'x': 2, 'u': 4, 'U': 8}[c] + 2
		if len(expr) >= n && hexRE.MatchString(expr[2:n]) {
			return `\x{` + expr[2:n] + "}", n, ""
		}
	case 'w', 'W', 'd', 'D', 's', 'S':
		set := map[byte]string{'w': wordSet, 's': spaceSet, 'd': `\p{Nd}`}[c|32]
		if c <= 'Z' {
			if inClass {
				// Expand a complemented class before nesting it.
				re, err := syntax.Parse("[^"+set+"]", syntax.Perl)
				if err != nil {
					return "", 0, unreadable
				}
				return inverseSet(re), 2, ""
			}
			set = "^" + set
		}
		if inClass {
			return set, 2, ""
		}
		return "[" + set + "]", 2, ""
	case 'Q', 'E', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return "", 0, unreadable
	}
	return expr[:2], 2, ""
}

func inverseSet(re *syntax.Regexp) string {
	var b strings.Builder
	for i := 0; i+1 < len(re.Rune); i += 2 {
		b.WriteString(`\x{` + strconv.FormatInt(int64(re.Rune[i]), 16) + "}")
		if re.Rune[i] != re.Rune[i+1] {
			b.WriteString(`-\x{` + strconv.FormatInt(int64(re.Rune[i+1]), 16) + "}")
		}
	}
	return b.String()
}

func charClass(expr string) (string, int, string) {
	i := 1
	if i < len(expr) && expr[i] == '^' {
		i++
	}
	if i < len(expr) && expr[i] == ']' {
		i++
		if i+1 < len(expr) && expr[i] == '-' && expr[i+1] != ']' {
			return "", 0, "character range starting with ]"
		}
	}
	var out strings.Builder
	out.WriteString(expr[:i])
	for i < len(expr) {
		c := expr[i]
		switch c {
		case '\\':
			part, n, reason := escape(expr[i:], true)
			if reason != "" {
				return "", 0, reason
			}
			out.WriteString(part)
			i += n
			continue
		case '[':
			return "", 0, "unescaped [ in character class"
		case ']':
			return out.String() + "]", i + 1, ""
		case '&', '-', '~':
			if i+1 < len(expr) && expr[i+1] == c {
				return "", 0, "ambiguous character class operator (&&, --, or ~~)"
			}
		}
		out.WriteByte(c)
		i++
	}
	return "", 0, unreadable
}

func foldI(token string) string {
	single, err := regexp.Compile("(?i)^(?:" + token + ")$")
	if err != nil {
		return token
	}
	hits := 0
	for _, c := range []string{"i", "İ", "ı"} {
		if single.MatchString(c) {
			hits++
		}
	}
	if hits == 0 || hits == 3 {
		return token
	}
	if strings.HasPrefix(token, "[") {
		i := 1
		if token[i] == '^' {
			i++
		}
		if token[i] == ']' || token[i] == '-' {
			i++
		}
		return token[:i] + "iİı" + token[i:]
	}
	return "[iİı]"
}
