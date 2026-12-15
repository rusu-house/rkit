package delivery

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"rkit/internal/core"
)

func TestGenericPlacement(t *testing.T) {
	home := isolatedHome(t)
	guide := filepath.Join(home, "job", "GUIDE.md")
	skills := filepath.Join(home, "job", "skills")
	o := options{agent: "configured"}
	if err := o.parse([]string{"--agent", "generic", "--instructions", guide, "--skills", skills}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := o.place(); err != nil {
			t.Fatal(err)
		}
	}
	text, err := os.ReadFile(guide)
	if err != nil || strings.Count(string(text), instructions("interactive")) != 1 {
		t.Fatalf("expected one copy of the shared instructions: %v", err)
	}
	retro, err := os.ReadFile(filepath.Join(skills, "retro/SKILL.md"))
	if err != nil || !strings.Contains(string(retro), "~/.local/state/rkit/learnings") {
		t.Fatalf("generic learning path: %v", err)
	}
	for _, path := range []string{".claude", ".codex", ".agents", ".local"} {
		if exists(filepath.Join(home, path)) {
			t.Errorf("unexpected installation in %s", path)
		}
	}
	if _, err := o.kinds(); err == nil {
		t.Fatal("generic is not a native agent")
	}
}

func TestUpgradeMovesSourcesWithoutRetiringSkillsOrRules(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	share := os.Getenv("RKIT_ROOT")
	rule := "rules/security.md"
	skill := "skills/retro/SKILL.md"
	personal := filepath.Join(home, ".claude", rule)
	if err := stageFile(personal, []byte("personal"), false); err != nil {
		t.Fatal(err)
	}
	install := func(agent string, remove bool) {
		t.Helper()
		if err := (options{agent: agent, remove: remove}).install(); err != nil {
			t.Fatal(err)
		}
	}
	install("all", false)
	// Recreate the previous manifest and the paths referenced by Codex.
	for _, rel := range []string{rule, skill} {
		if err := stageFile(filepath.Join(share, "claude", rel), bundled("shared/"+rel), false); err != nil {
			t.Fatal(err)
		}
	}
	profile := object{"agents": []string{"codex", "claude"}, "assets": []string{"claude/" + rule, "claude/" + skill}}
	if err := core.AtomicJSON(filepath.Join(share, "install-profile.json"), profile); err != nil {
		t.Fatal(err)
	}
	checkFile := func(path, want string) {
		t.Helper()
		got, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(got), want) {
			t.Errorf("missing expected content in %s: %v", path, err)
		}
	}
	install("claude", false)
	checkFile(filepath.Join(share, "claude", rule), string(bundled("shared/"+rule)))
	checkFile(personal, string(bundled("shared/"+rule)))
	install("codex", false)
	checkFile(filepath.Join(home, ".codex/AGENTS.md"), filepath.Join(share, "shared/rules"))
	checkFile(filepath.Join(home, ".agents", skill), filepath.Join(home, ".codex/rkit/learnings"))
	if exists(filepath.Join(share, "claude", rule)) {
		t.Error("legacy rule remained after both upgrades")
	}
	install("all", true)
	checkFile(personal, "personal")
}

func TestAutonomousPlacement(t *testing.T) {
	home := isolatedHome(t)
	guide, skills := filepath.Join(home, "GUIDE.md"), filepath.Join(home, "skills")
	o := options{agent: "generic", instructions: guide, skills: skills, mode: "autonomous", targets: []string{"db/migrations/001.sql"}}
	if err := o.place(); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(guide)
	if err != nil || !strings.Contains(string(text), "# DB マイグレーション") || strings.Contains(string(text), "# API・認証境界") {
		t.Fatalf("unexpected rule selection: %s %v", text, err)
	}
	if entries, err := os.ReadDir(skills); err != nil || len(entries) != 0 {
		t.Fatalf("interactive skills leaked into autonomous mode: %v %v", entries, err)
	}
	personal := filepath.Join(skills, "retro", "SKILL.md")
	if err := stageFile(personal, []byte("personal"), false); err != nil {
		t.Fatal(err)
	}
	o.targets = []string{"src/api/users.go"}
	if err := o.place(); err == nil {
		t.Fatal("accepted a conflicting interactive skill")
	}
	for path, want := range map[string]string{guide: string(text), personal: "personal"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("conflict changed %s: %v", path, err)
		}
	}
}

func TestInstalledAssets(t *testing.T) {
	// A checkout can contain personal settings. Only tracked distribution files
	// belong in the binary, and every tracked skill must ship with its references.
	cmd := exec.Command("git", "ls-files", "-z", "--", ".claude-plugin", "claude", "shared", ":!claude/settings.local.json.example")
	cmd.Dir = "../.."
	data, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
	for _, name := range want {
		if !slices.Contains(manifest, name) {
			t.Errorf("missing from assets.go: %s", name)
		}
	}
	for _, name := range manifest {
		if !slices.Contains(want, name) {
			t.Errorf("unexpected embedded file: %s", name)
		}
	}
}
