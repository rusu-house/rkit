package review

import (
	"bytes"
	"strings"
	"testing"
)

func TestNormalizeDiff(t *testing.T) {
	const patch = "diff --git a/x b/x\nindex 12..34\n@@ -1 +1 @@\n line\r\n+new\n" +
		"diff --git a/y b/y\nindex 41..42\nBinary files a/y and b/y differ\n"
	for _, test := range []struct {
		from, to string
		same     bool
	}{
		{"12..34", "56..78", true},
		{"@@ -1 +1 @@", "@@ -3 +3 @@ somewhere", true},
		{"line\r", "line", false},
		{"+new", "+ new", false},
		{"41..42", "43..42", false},
	} {
		before := normalizeDiff([]byte(patch))
		after := normalizeDiff([]byte(strings.Replace(patch, test.from, test.to, 1)))
		if bytes.Equal(before, after) != test.same {
			t.Errorf("unexpected comparison for %q -> %q", test.from, test.to)
		}
	}
}
