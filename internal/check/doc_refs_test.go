package check

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"slices"
	"strings"
	"testing"
)

func TestDocumentReferences(t *testing.T) {
	headings := anchors("# 配布\n## `make check` と Run [here](x.md)!\n~~~\n# 隠す\n~~~\n## 配布\n## _Setup_ と **太字** と snake_case\n## `_init_`\n")
	if got := core.SortedKeys(headings); !slices.Equal(got, []string{"_init_", "make-check-と-run-here", "setup-と-太字-と-snake_case", "配布", "配布-1"}) {
		t.Fatal(got)
	}
	d := docIndex{paths: map[string]bool{"docs/setup.md": true}, dirs: map[string]bool{}, headings: map[string]map[string]bool{"docs/setup.md": headings}, checks: []string{"check-code"}, cli: []string{"install"}, make: []string{"check"}}
	var found []string
	text := "[a](setup.md#配布-1) [b](setup.md#消えた節) [c](../../x.md)\n`docs/gone.md:12` `docs/<name>`\n~~~sh\n$ rkit gone && make nope\ngo run ./cmd/check check-code\n~~~\n~~~text\nmake text\n[x](gone.md)\n~~~\n"
	for _, row := range markdown(text) {
		d.scan("docs/example.md", row, func(_ string, target string) { found = append(found, target) })
	}
	if !slices.Equal(found, []string{"setup.md#消えた節", "../../x.md", "docs/gone.md", "gone", "nope"}) {
		t.Fatal(found)
	}
}

func TestSkillDocuments(t *testing.T) {
	root := fixture(t)
	entry := filepath.Join(root, "shared/skills/a/SKILL.md")
	reference := filepath.Join(root, "shared/skills/a/references/detail.md")
	write(t, entry, "---\nname: a\ndescription: test\n---\n# a（紹介）\n[詳細](references/detail.md) `[[other]]`\n")
	write(t, reference, "[a](../SKILL.md)\n~~~/\n[[invalid]]\n~~~")
	if _, err := git(root, nil, "add", "--", "."); err != nil {
		t.Fatal(err)
	}
	for _, check := range []string{"skill-links", "skill-shape"} {
		var out bytes.Buffer
		if Run(root, []string{check}, &out, &out) != 0 {
			t.Fatal(out.String())
		}
	}
	write(t, reference, "[outside](../../b/SKILL.md)\n[[missing]]\n"+strings.Repeat("line\n", 300))
	for check, want := range map[string]string{"skill-links": "../../b/SKILL.md", "skill-shape": "[[missing]]"} {
		var out bytes.Buffer
		if Run(root, []string{check}, &out, &out) != 1 || !strings.Contains(out.String(), want) {
			t.Fatal(out.String())
		}
		if check == "skill-shape" && !strings.Contains(out.String(), "table of contents") {
			t.Fatal(out.String())
		}
	}
}

func TestPublicDiagnostics(t *testing.T) {
	if !publicFile("internal/check/doc_refs_test.go") {
		t.Fatal("Go tests must be checked for public content")
	}
	root := fixture(t)
	file := filepath.Join(root, "README.md")
	write(t, file, "private key\nhttps://example.com/home/guide/\n")
	if _, err := git(root, nil, "add", "--", "."); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if Run(root, []string{"check-public"}, &out, &out) != 0 {
		t.Fatal(out.String())
	}
	violations, err := os.ReadFile("../../tests/fixtures/check-public/violations.txt")
	if err != nil {
		t.Fatal(err)
	}
	write(t, file, string(violations))
	out.Reset()
	if Run(root, []string{"check-public"}, &out, &out) != 1 || strings.Contains(out.String(), "sensitive") {
		t.Fatal(out.String())
	}
	for i, rule := range []string{"OSS001", "OSS002", "OSS003", "OSS001", "OSS001", "OSS003", "OSS003", "OSS002", "OSS002", "OSS002"} {
		s := fmt.Sprintf("README.md:%d: %s", i+1, rule)
		if !strings.Contains(out.String(), s) {
			t.Errorf("%s missing from %s", s, out.String())
		}
	}
}

func TestIssuesInComments(t *testing.T) {
	source := "package x\nvar example = \"// #12\"\nvar a = 1 // see #２３\n/* long\n #34 */\n"
	var got []int
	for i, line := range goComments(source) {
		if hasIssue(line) {
			got = append(got, i+1)
		}
	}
	if !slices.Equal(got, []int{3, 5}) {
		t.Fatal(got)
	}
	for _, line := range []string{"[section](#3-reference)", "&#123;", "C#1", "色は `#fff`"} {
		if hasIssue(line) {
			t.Error(line)
		}
	}
}
