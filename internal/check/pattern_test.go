package check

import "testing"

func TestRefused(t *testing.T) {
	for _, expr := range []string{`\<a\>`, `\b{end}`, `[a&&b]`, `[a--b]`, `[a~~b]`, `[[:alpha:]]`, `(?x)a b`, `(?U)a+`, `(?R)a$`, `(?-u:a)`, `(?-i)a`, `\pL`, `[\p{L}]`, `\x{41}`, `(?<foo>a)`, `a**`, `a{2}{3}`, `a???`, `a*+a`, `^*a`, `\b+a`, `abc(?i)DEF`, `(?:(?i)a)`, `a{ 1 }`, `[]-a]`, `(?P<1a>x)`} {
		if _, reason := compile(expr); reason == "" {
			t.Errorf("accepted %s", expr)
		}
	}
}

func TestUnicodePatterns(t *testing.T) {
	for _, tc := range []struct{ expr, hit, miss string }{
		{`(?i)\bkiwi\b`, "—kıwı", "語kiwi"},
		{`(?i)(?P<id>ki)wi`, "KİWİ", "kwi"},
		{`(?i)k(?-i:i)wi`, "kiwİ", "kıwı"},
		{`(?i)[^a-z]`, "é", "ı"},
		{`(?i)[^\u0130]`, "z", "i"},
		{`(?i)\U00000131`, "I", "l"},
		{`(?i)[k-ı]`, "I", "!"},
		{`(?i)[^\W\d_]`, "İ", "1"},
		{`(?i)[i-]`, "ı", "."},
		{`(?i)[]i]`, "ı", "."},
		{`(?i)[^]i]`, ".", "ı"},
		{`(?iu)a`, "A", "b"},
		{`(?i)account[_\s-]*id\D{0,20}\d{6,}`, "account_id \x00 1234567", "account_id x"},
		{`\b\w+\b`, "日本語", "!"},
		{`^\B.`, "。", "語"},
	} {
		p, reason := compile(tc.expr)
		if p.re == nil || !p.match(tc.hit) || p.match(tc.miss) {
			t.Errorf("%s: %s", tc.expr, reason)
		}
	}
}
