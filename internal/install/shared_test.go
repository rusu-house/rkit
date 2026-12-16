package install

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

func TestUpgradeRemovesRetiredAssets(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	share := os.Getenv("RKIT_ROOT")
	personal := filepath.Join(home, ".claude/rules/security.md")
	if err := stageFile(personal, []byte("personal"), false); err != nil {
		t.Fatal(err)
	}
	install := func(remove bool) {
		t.Helper()
		if err := (options{agent: "all", remove: remove}).install(); err != nil {
			t.Fatal(err)
		}
	}
	install(false)
	retired := filepath.Join(share, "shared/rules/retired.md")
	if err := stageFile(retired, []byte("retired"), false); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(share, "install-profile.json")
	profile, err := core.Object(path)
	if err != nil {
		t.Fatal(err)
	}
	profile["assets"] = append(core.Array(profile["assets"]), "shared/rules/retired.md")
	if err := core.AtomicJSON(path, profile); err != nil {
		t.Fatal(err)
	}
	install(false)
	if exists(retired) {
		t.Error("retired rule remained after upgrade")
	}
	if got, err := old(personal); err != nil || got != string(bundled("shared/rules/security.md")) {
		t.Error("bundled rule not installed", err)
	}
	install(true)
	if got, err := old(personal); err != nil || got != "personal" {
		t.Error("personal rule not restored", got, err)
	}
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
