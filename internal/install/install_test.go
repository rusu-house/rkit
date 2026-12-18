package install

import (
	"os"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/testkit"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	testkit.Isolate()
	os.Exit(m.Run())
}

func isolatedHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"XDG_DATA_HOME", "XDG_CONFIG_HOME", "CODEX_HOME", "PI_CODING_AGENT_DIR", "CLAUDE_HOME", "CLAUDE_CONFIG_DIR", "RKIT_CONFIG", "RKIT_SKILLS_DIR"} {
		t.Setenv(name, "")
	}
	t.Setenv("HOME", home)
	t.Setenv("RKIT_ROOT", filepath.Join(home, ".local/share/rkit"))
	return home
}
func TestPlanRefusesPersonalSkillBeforeWriting(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	if err := os.MkdirAll(filepath.Join(home, ".agents/skills/retro"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := (options{agent: "all"}).install(); err == nil || !strings.Contains(err.Error(), "Personal skill already exists") {
		t.Fatalf("did not refuse the personal skill: %v", err)
	}
	for _, p := range []string{".claude/settings.json", ".codex/hooks.json", core.InstalledBin(""), ".local/share/rkit/claude/settings.json"} {
		if exists(filepath.Join(home, p)) {
			t.Fatalf("wrote %s before validation", p)
		}
	}
}

func TestSkillClaimUsesDirectoryDefaults(t *testing.T) {
	home := isolatedHome(t)
	parent := filepath.Join(home, "skills")
	root := filepath.Join(parent, "example")
	marker := filepath.Join(root, "rkit-managed")
	if err := (change{path: marker, claim: true}).apply(""); err != nil {
		t.Fatal(err)
	}
	if got, want := inspect(t, root).mode, inspect(t, parent).mode; got != want {
		t.Fatalf("skill mode %v does not match the default directory mode %v", got, want)
	}
	download, err := stageDir(home, 0700)
	if err != nil {
		t.Fatal(err)
	}
	if mode := inspect(t, download).mode; mode&0077 != 0 {
		t.Fatalf("release download directory is not private: %v", mode)
	}
}

func TestInstallRejectsSymlinkBeforeParentTraversal(t *testing.T) {
	home := isolatedHome(t)
	link := filepath.Join(home, "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", link+"/../data")
	err := (options{agent: "codex"}).install()
	if err == nil || err.Error() != "Symlink in install path: "+link {
		t.Fatalf("expected refusal for %s, got %v", link, err)
	}
	if exists(filepath.Join(home, "data")) {
		t.Fatal("install wrote through a cleaned path")
	}
}
