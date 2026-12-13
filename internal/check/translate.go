package check

import (
	"strings"
	"unicode/utf8"
)

// Keep the Python-compatible subset of patterns accepted by the Rust check.
// Incompatible constructs are rejected before handing the result to regexp.
func translate(expr string) (string, string) {
	const (
		start = iota
		atom
		assertion
		repeat
		lazy
	)
	last := start
	var out strings.Builder
	ignore := []bool{false}
	leading := true
	for len(expr) > 0 {
		c, n := utf8.DecodeRuneInString(expr)
		token := expr[:n]
		fold := ignore[len(ignore)-1]
		flagsOnly := false
		var reason string
		switch c {
		case '\\':
			token, n, reason = escape(expr, false)
			if len(expr) > 1 && strings.ContainsRune("AbBzZG", rune(expr[1])) {
				last = assertion
			} else {
				last = atom
				if fold {
					token = foldI(token)
				}
			}
		case '[':
			token, n, reason = charClass(expr)
			last = atom
			if fold {
				token = foldI(token)
			}
		case '(':
			if strings.HasPrefix(expr, "(?") {
				token, n, fold, flagsOnly, reason = group(expr, leading, fold)
			}
			if flagsOnly {
				ignore[0] = fold
			} else {
				ignore = append(ignore, fold)
				last = start
			}
		case ')':
			if len(ignore) > 1 {
				ignore = ignore[:len(ignore)-1]
			}
			last = atom
		case '|':
			last = start
		case '^', '$':
			last = assertion
		case '*', '+', '?', '{':
			if c == '{' {
				token = repeatRE.FindString(expr)
				if token == "" {
					if part := spacedRE.FindString(expr); strings.ContainsAny(part, "0123456789") && strings.ContainsAny(part, " \t\r\n\f") {
						return "", "whitespace inside braces"
					}
					return "", unreadable
				}
				n = len(token)
				// Rust accepts leading zeros, which Go reads as a literal.
				parts := strings.Split(token[1:n-1], ",")
				if parts[0] == "" {
					return "", unreadable
				}
				for i, part := range parts {
					if part != "" {
						parts[i] = strings.TrimLeft(part, "0")
						if parts[i] == "" {
							parts[i] = "0"
						}
					}
				}
				token = "{" + strings.Join(parts, ",") + "}"
			}
			switch {
			case last == assertion:
				return "", "repeated anchor or word boundary"
			case last == repeat && c == '?':
				last = lazy
			case last == repeat && c == '+':
				return "", "`*+`, `++`, `?+`, `{…}+`"
			case last == repeat || last == lazy:
				return "", "repeated quantifier"
			case last == atom:
				last = repeat
			}
		default:
			last = atom
			if fold && strings.ContainsRune("iIİı", c) {
				token = "[iİı]"
			}
		}
		if reason != "" {
			return "", reason
		}
		leading = leading && flagsOnly
		expr = expr[n:]
		out.WriteString(token)
	}
	return out.String(), ""
}

func group(expr string, leading, fold bool) (string, int, bool, bool, string) {
	body := expr[2:]
	if strings.HasPrefix(body, "<") && !strings.HasPrefix(body, "<=") && !strings.HasPrefix(body, "<!") {
		return "", 0, false, false, "unsupported named group syntax"
	}
	if strings.HasPrefix(body, "P<") {
		name, _, ok := strings.Cut(body[2:], ">")
		if !ok {
			return "", 0, false, false, unreadable
		}
		if !nameRE.MatchString(name) {
			return "", 0, false, false, groupName
		}
		n := len(name) + 5
		return expr[:n], n, fold, false, ""
	}
	end := strings.IndexAny(body, ":)")
	if end < 0 {
		return "", 0, false, false, unreadable
	}
	flags := body[:end]
	if flags == "" && body[end] == ')' {
		return "", 0, false, false, unreadable
	}
	on, off, minus := strings.Cut(flags, "-")
	if strings.Contains(flags, "x") {
		return "", 0, false, false, verbose
	}
	if strings.ContainsAny(flags, "UR") || strings.Contains(off, "u") {
		return "", 0, false, false, rustFlag
	}
	if strings.Contains(on, "i") {
		fold = true
	} else if strings.Contains(off, "i") {
		fold = false
	}
	global := body[end] == ')'
	if global && (!leading || minus) {
		return "", 0, false, false, lateFlag
	}
	flags = strings.ReplaceAll(flags, "u", "")
	token := "(?" + flags + body[end:end+1]
	if flags == "" && global {
		token = ""
	}
	return token, end + 3, fold, global, ""
}
