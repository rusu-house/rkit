package install

import (
	"maps"
	"os"
	"path/filepath"
	"rkit/internal/config"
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
	if err := (change{kind: claimSkill, path: marker}).apply(""); err != nil {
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

func TestSetupChecksConfigBeforeChanges(t *testing.T) {
	for _, tc := range []struct{ agent, key, data string }{
		{"claude,codex", "review_selection", `{"review_selection":"one-or-all"}`},
		{"codex", "components.review-gate", `{"components":{"review-gate":"off"}}`},
		{"all", "components.pr-explain-nudge", `{"components":{"pr-explain-nudge":"shadow"}}`},
		{"claude", "workers", `{"workers":false}`},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			home := isolatedHome(t)
			t.Setenv("PATH", home)
			path := filepath.Join(home, "settings.json")
			if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("RKIT_CONFIG", path)
			before := files(t, home)
			for _, o := range []options{{agent: tc.agent, list: true}, {agent: tc.agent, dry: true}, {agent: tc.agent}} {
				if err := o.install(); err == nil || !strings.Contains(err.Error(), tc.key) {
					t.Fatalf("expected a diagnostic for %s with %+v, got %v", tc.key, o, err)
				}
				if !maps.Equal(before, files(t, home)) {
					t.Fatal("wrote files before checking the configuration")
				}
			}
		})
	}
}

func TestSetupChecksSavedConfig(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	path := filepath.Join(home, "original.json")
	if err := core.AtomicJSON(path, object{"orchestrator": "codex"}); err != nil {
		t.Fatal(err)
	}
	o := options{agent: "codex"}
	t.Setenv("RKIT_CONFIG", path)
	if err := o.install(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RKIT_CONFIG", "")
	if err := core.AtomicJSON(path, object{"review_selection": "all"}); err != nil {
		t.Fatal(err)
	}
	// An upgrade can restore the config from the profile even if the pointer is missing.
	if err := os.Remove(config.Pointer()); err != nil {
		t.Fatal(err)
	}
	before := files(t, home)
	for _, attempt := range []options{o, {agent: "configured", list: true}, {agent: "all", dry: true}} {
		if err := attempt.install(); err == nil || !strings.Contains(err.Error(), "review_selection") {
			t.Fatalf("expected invalid saved config to block replacement, got %v", err)
		}
		if !maps.Equal(before, files(t, home)) {
			t.Fatal("changed an existing installation")
		}
	}
	// An explicit, compatible replacement takes precedence over the old profile.
	clean := filepath.Join(home, "replacement.json")
	if err := core.AtomicJSON(clean, object{"orchestrator": "codex"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RKIT_CONFIG", clean)
	if err := o.install(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RKIT_CONFIG", "")
	if got, err := config.Path(); err != nil || got != clean {
		t.Fatalf("installed config = %q, want %q (%v)", got, clean, err)
	}
	t.Setenv("RKIT_CONFIG", path)
	if err := (options{agent: "all", remove: true}).install(); err != nil {
		t.Fatalf("cannot disconnect with retired settings: %v", err)
	}
}
