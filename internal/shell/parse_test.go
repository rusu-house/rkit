package shell

import (
	"strings"
	"testing"
)

// outline writes words as a|b, inner scripts as (...) and here-documents as <...>.
func outline(script []Command) string {
	var out []string
	for _, c := range script {
		text := strings.Join(c.Words, "|")
		for _, inner := range c.Inner {
			text += "(" + outline(inner) + ")"
		}
		for _, body := range c.Bodies {
			text += "<" + outline(body) + ">"
		}
		out = append(out, text)
	}
	return strings.Join(out, "; ")
}

func TestParse(t *testing.T) {
	for script, want := range map[string]string{
		`a 'b & c' "d#e" # it's a note`:      `a|b & c|d#e`,
		`a '#b' \#c d#e`:                     `a|#b|#c|d#e`,
		`a 1 >f 2>'out file' 3 2>&1; b`:      `a|1|3; b`,
		`a 1 >f&&b &>f <<<"x y" c`:           `a|1; b|c`,
		`a 1&>f; b 1>f`:                      `a|1; b`,
		"a \"$(b c)\" \"`d e`\"":             `a|$_|$_(b|c)(d|e)`,
		`a "$(b "it's")" $'c\'d' && e`:       `a|$_|$c'd(b|it's); e`,
		`a $(b ')' "(" \)) && c`:             `a|$_(b|)|(|)); c`,
		`a $((1 + (2))) <(b) c`:              `a|$_|$_|c((1|+; (2)))(b)`,
		`(cd a && b) && c`:                   `(cd|a; b); c`,
		`f() { a; }; case x in b) c;; esac`:  `f; (); {|a; }; case|x|in|b; c; esac`,
		"a <<'E' && b\nc 'd\nE\ne":           "a; b; <c|d\n; d>; e",
		"a <<-E\n\tb\n\tE\nc":                `a; <b>; c`,
		"a \"$(b <<'E'\nit's \" (\nE\n)\" c": "a|$_|c(b; <its \" (\n; s| (\n; ()>)",
		"a <<E\nb":                           `a; b`,
		"it's broken\na b \\":                `its broken` + "\na b \\" + `; s|broken; a|b`,
		"a \"b\nc $(d":                       "a|b\nc $_(d); b; c|$_(d)",
		"# only a note":                      ``,
		"a \\\n  b":                          `a|b`,
	} {
		if got := outline(Parse(script)); got != want {
			t.Errorf("%q:\n got %q\nwant %q", script, got, want)
		}
	}
}
