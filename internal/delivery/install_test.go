package delivery

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/core"
	"strings"
	"testing"
)

func isolatedHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"XDG_DATA_HOME", "XDG_CONFIG_HOME", "CODEX_HOME", "CLAUDE_HOME", "CLAUDE_CONFIG_DIR", "RKIT_CONFIG", "RKIT_SKILLS_DIR"} {
		t.Setenv(name, "")
	}
	t.Setenv("HOME", home)
	t.Setenv("RKIT_ROOT", filepath.Join(home, ".local/share/rkit"))
	return home
}
func migratePrevious(t *testing.T, home string) {
	t.Helper()
	cmd := exec.Command("python3", "../../scripts/migrate.py", "--apply")
	cmd.Env = []string{"HOME=" + home}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}

func TestPreviousInstall(t *testing.T) {
	home := isolatedHome(t)
	rust := os.Getenv("RKIT_REFERENCE")
	if rust == "" {
		t.Skip("make parity enables comparison with the reference CLI")
	}
	if !filepath.IsAbs(rust) {
		t.Fatal("RKIT_REFERENCE must be absolute")
	}
	settings := filepath.Join(home, ".claude/settings.json")
	ledger := filepath.Join(home, ".local/state/ai-harness/runs/repo/id/status.json")
	for path, record := range map[string]object{settings: {"theme": "blue"}, ledger: {"state": "waiting", "revision": 14}} {
		if err := core.AtomicJSON(path, record); err != nil {
			t.Fatal(err)
		}
	}
	runRust := func(verb string) {
		cmd := exec.Command(rust, verb, "--agent=all")
		cmd.Dir = home
		cmd.Env = []string{"HOME=" + home, "AI_HARNESS_ROOT=" + filepath.Join(home, ".local/share/ai-harness"), "PATH=" + home}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", verb, err, out)
		}
	}
	runRust("install")
	trust := filepath.Join(home, ".codex/config.toml")
	read := func(path string) []byte {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	previousTrust, previousState := read(trust), read(ledger)
	migratePrevious(t, home)
	t.Setenv("PATH", home)
	ledger = filepath.Join(home, ".local/state/rkit/runs/repo/id/status.json")
	if !bytes.Equal(previousState, read(ledger)) || !regular(filepath.Join(home, ".claude/.rkit-settings-baseline.json")) {
		t.Fatal("migration did not preserve state and settings")
	}
	prefs, err := core.Object(settings)
	if err != nil {
		t.Fatal(err)
	}
	prefs["theme"] = "green"
	if err := core.AtomicJSON(settings, prefs); err != nil {
		t.Fatal(err)
	}
	opts := options{agent: "all"}
	if err := opts.install(); err != nil {
		t.Fatal(err)
	}
	updatedTrust := read(trust)
	if len(updatedTrust) == 0 || bytes.Equal(previousTrust, updatedTrust) {
		t.Fatal("trusted hashes did not follow the new hook command")
	}
	if err := opts.install(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(updatedTrust, read(trust)) {
		t.Fatal("trusted hashes changed on reapply")
	}
	opts.remove = true
	if err := opts.install(); err != nil {
		t.Fatal(err)
	}
	restored, err := core.Object(settings)
	if err != nil || len(restored) != 1 || restored["theme"] != "green" {
		t.Fatalf("personal edit lost: %v (%v)", restored, err)
	}
	if !bytes.Equal(previousState, read(ledger)) {
		t.Fatal("upgrading changed suspended run state")
	}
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
