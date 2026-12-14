package run

import (
	"strings"
	"testing"
)

func TestGuideAsksForSplitParts(t *testing.T) {
	dir := t.TempDir()
	for role, want := range map[string]string{
		"implementer":  "writes outside your write scope",
		"migrator":     "writes outside your write scope",
		"investigator": "sources you cannot read from here",
		"planner":      "",
		"reviewer":     "",
		"ci-manager":   "",
	} {
		text := renderGuide(dir, role)
		if strings.Contains(text, "so the coordinator can assign it") != (want != "") || !strings.Contains(text, want) {
			t.Fatalf("%s:\n%s", role, text)
		}
	}
}
