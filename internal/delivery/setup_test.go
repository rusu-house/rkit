package delivery

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"rkit/internal/core"
)

func stubAt(t *testing.T, path, script string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+script+"\n"), 0700); err != nil {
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
		stubAt(t, bin, `echo called > "$HOME/invoked"; echo 'rkit 1.0.1'`)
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
	for _, flag := range []string{"--dry-run", "--list", "--help", "--bad-option"} {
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

func TestMigratePluginAndHook(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	stubAt(t, filepath.Join(home, "claude"), `
case "$*" in
 "plugin marketplace list --json")
   printf '[{"name":"ai-harness","source":"directory","path":"%s"}]\n' "$RKIT_ROOT" ;;
 "plugin list --json") echo '[{"id":"ai-harness@ai-harness","scope":"user"}]' ;;
 *) echo "$*" >> "$HOME/actions";;
esac`)
	skill := filepath.Join(home, ".agents/skills/code-review")
	legacy := filepath.Join(skill, "ai-harness-managed")
	doc := filepath.Join(home, ".codex/AGENTS.md")
	if err := core.AtomicText(legacy, []byte("ai-harness\n")); err != nil {
		t.Fatal(err)
	}
	if err := core.AtomicText(doc, []byte("personal\n<!-- BEGIN ai-harness -->\nold instructions\n<!-- END ai-harness -->\n")); err != nil {
		t.Fatal(err)
	}
	hooks := filepath.Join(home, ".codex/hooks.json")
	if err := core.AtomicJSON(hooks, object{"hooks": object{"SessionStart": []any{object{"hooks": []any{
		object{"statusMessage": "ai-harness-managed", "command": "old codex-hook"},
		object{"command": "personal-hook"},
	}}}}}); err != nil {
		t.Fatal(err)
	}
	if err := (options{agent: "all", plugin: true}).install(); err != nil {
		t.Fatal(err)
	}
	if exists(legacy) || !regular(filepath.Join(skill, "rkit-managed")) {
		t.Fatal("skill ownership not migrated")
	}
	if text, err := old(doc); err != nil || !strings.Contains(text, "personal") || strings.Contains(text, "old instructions") || strings.Count(text, "<!-- BEGIN rkit -->") != 1 {
		t.Fatal("instruction migration", err)
	}
	want := "plugin uninstall ai-harness@ai-harness --scope user --keep-data\nplugin marketplace remove ai-harness\nplugin marketplace add " + os.Getenv("RKIT_ROOT") + "\nplugin install rkit@rkit --scope user\n"
	if b, err := os.ReadFile(filepath.Join(home, "actions")); err != nil || string(b) != want {
		t.Fatalf("migration: %q %v", b, err)
	}
	if err := (options{agent: "codex"}).install(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(hooks)
	if err != nil || strings.Count(string(b), "rkit codex-hook") != len(events) || strings.Contains(string(b), "old codex-hook") || strings.Count(string(b), "personal-hook") != 1 {
		t.Fatalf("unexpected hooks: %s %v", b, err)
	}
}

func TestCheckoutRefusesOtherRkit(t *testing.T) {
	home := isolatedHome(t)
	bin := core.InstalledBin(home)
	stubAt(t, bin, `echo invoked > "$HOME/invoked"`)
	for _, command := range []string{"rkit.sh", "uninstall.sh"} {
		cmd := exec.Command(filepath.Join("..", "..", command), "test")
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), bin) || exists(filepath.Join(home, "invoked")) {
			t.Fatalf("%s did not refuse: %s, %v", command, out, err)
		}
	}
}

func TestUpgradePreviousModule(t *testing.T) {
	home := isolatedHome(t)
	bin := core.InstalledBin(home)
	if err := core.AtomicText(filepath.Join(home, "go.mod"), []byte("module ai-harness\n\ngo 1.22\n")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"rkit", "other"} {
		if err := core.AtomicText(filepath.Join(home, "cmd", name, "main.go"), []byte("package main\nfunc main(){panic(1)}\n")); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("go", "build", "-o", bin, "./cmd/"+name)
		cmd.Dir = home
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
		if core.IsRkit(bin) {
			t.Fatal("old module must not run as a current worker")
		}
		before := os.Getenv("PATH")
		t.Setenv("PATH", home)
		err := checkBinary(home)
		t.Setenv("PATH", before)
		if (err == nil) != (name == "rkit") {
			t.Fatal(name, err)
		}
	}
}
