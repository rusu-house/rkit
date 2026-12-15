package run

import (
	"strings"
	"testing"
)

func TestGuideAsksForSplitParts(t *testing.T) {
	dir := t.TempDir()
	for role, want := range map[string]string{
		"implementer":  "書き込み範囲の外への書き込み",
		"migrator":     "書き込み範囲の外への書き込み",
		"investigator": "ここから読めない資料",
		"planner":      "",
		"reviewer":     "",
		"ci-manager":   "",
	} {
		text := renderGuide(dir, role)
		if strings.Contains(text, "進行役が割り当てられるようにする") != (want != "") || !strings.Contains(text, want) {
			t.Fatalf("%s:\n%s", role, text)
		}
		if !strings.Contains(text, "手番の終え方") || strings.Contains(text, "%!") {
			t.Fatalf("%s: turn ending missing\n%s", role, text)
		}
		if strings.Contains(text, "相談役") == (role == "ci-manager") {
			t.Fatalf("%s: advisor mention does not match the role\n%s", role, text)
		}
	}
}
