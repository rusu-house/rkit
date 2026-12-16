package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"rkit/internal/core"
	"rkit/internal/testkit"
)

func stubAt(t *testing.T, path, script string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	testkit.Command(t, path, "#!/bin/sh\nset -eu\n"+script+"\n")
}

func unrelatedRkit(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho called > \"$HOME/invoked\"; echo 'rkit 1.0.1'\n"), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestSetupRefusesUnrelatedBinary(t *testing.T) {
	for _, onPath := range []bool{true, false} {
		home := isolatedHome(t)
		bin := core.InstalledBin(home)
		t.Setenv("PATH", home)
		if onPath {
			bin = filepath.Join(home, "rkit")
		}
		unrelatedRkit(t, bin)
		before := files(t, home)
		for _, action := range []string{"setup", "install"} {
			if code := Run(action, []string{"--agent", "codex"}); code == 0 {
				t.Fatal("accepted a conflicting binary")
			}
		}
		if err := checkBinary(home); err == nil || !strings.Contains(err.Error(), bin) {
			t.Fatalf("missing path %s: %v", bin, err)
		}
		unchanged(t, before)
		if len(files(t, home)) != len(before) {
			t.Fatal("unexpected writes or execution")
		}
	}
}

func TestSetupHerdrOptIn(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	log := filepath.Join(home, "actions")
	stubAt(t, filepath.Join(home, "brew"), `echo "$*" >> "$HOME/actions"; exit 1`)
	for _, flag := range []string{"--dry-run", "--list", "--bad-option"} {
		code := Run("setup", []string{"--with-herdr", "--agent", "codex", flag})
		if (code != 0) != (flag == "--bad-option") {
			t.Fatalf("%s: %d", flag, code)
		}
	}
	if exists(log) || exists(core.InstalledBin(home)) {
		t.Fatal("preview installed dependencies")
	}
	if Run("setup", []string{"--with-herdr", "--agent", "codex"}) == 0 || exists(core.InstalledBin(home)) {
		t.Fatal("ignored failed dependency")
	}
	stubAt(t, filepath.Join(home, "herdr"), `echo "$*" >> "$HOME/actions"`)
	if Run("setup", []string{"--with-herdr", "--agent", "codex"}) != 0 {
		t.Fatal("existing Herdr failed")
	}
	if b, err := os.ReadFile(log); err != nil || string(b) != "install herdr\n--version\n" {
		t.Fatalf("unexpected dependency commands: %q %v", b, err)
	}
}

func TestInstallKeepsPersonalHooksAndInstructions(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	stubAt(t, filepath.Join(home, "claude"), `
case "$*" in
 "plugin marketplace list --json"|"plugin list --json") echo '[]' ;;
 *) echo "$*" >> "$HOME/actions";;
esac`)
	doc := filepath.Join(home, ".codex/AGENTS.md")
	if err := core.AtomicText(doc, []byte("personal\n")); err != nil {
		t.Fatal(err)
	}
	hooks := filepath.Join(home, ".codex/hooks.json")
	if err := core.AtomicJSON(hooks, object{"hooks": object{"SessionStart": []any{object{"hooks": []any{object{"command": "personal-hook"}}}}}}); err != nil {
		t.Fatal(err)
	}
	if err := (options{agent: "all", plugin: true}).install(); err != nil {
		t.Fatal(err)
	}
	want := "plugin marketplace add " + os.Getenv("RKIT_ROOT") + "\nplugin install rkit@rkit --scope user\n"
	if b, err := os.ReadFile(filepath.Join(home, "actions")); err != nil || string(b) != want {
		t.Fatalf("plugin registration: %q %v", b, err)
	}
	if err := (options{agent: "codex"}).install(); err != nil {
		t.Fatal(err)
	}
	if text, err := old(doc); err != nil || !strings.HasSuffix(text, "personal\n") || strings.Count(text, "<!-- BEGIN rkit -->") != 1 {
		t.Fatalf("unexpected instructions: %s %v", text, err)
	}
	b, err := os.ReadFile(hooks)
	if err != nil || strings.Count(string(b), "rkit codex-hook") != len(events) || strings.Count(string(b), "personal-hook") != 1 {
		t.Fatalf("unexpected hooks: %s %v", b, err)
	}
}

func TestCheckoutRefusesOtherRkit(t *testing.T) {
	home := isolatedHome(t)
	bin := core.InstalledBin(home)
	unrelatedRkit(t, bin)
	for _, command := range []string{"rkit.sh", "uninstall.sh"} {
		cmd := exec.Command(filepath.Join("..", "..", command), "test")
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), bin) || exists(filepath.Join(home, "invoked")) {
			t.Fatalf("%s did not refuse: %s, %v", command, out, err)
		}
	}
}

func TestSetupRefusesUnknownBinary(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	bin := core.InstalledBin(home)
	unrelatedRkit(t, bin)
	if err := checkBinary(home); err == nil || !strings.Contains(err.Error(), bin) || exists(filepath.Join(home, "invoked")) {
		t.Fatal(err)
	}
}
