package delivery

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCodexHerdrApproval(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	dir := filepath.Join(home, ".codex")
	guide := filepath.Join(dir, "AGENTS.md")
	const personal = "# Local instructions\n"
	if err := stageFile(guide, []byte(personal), false); err != nil {
		t.Fatal(err)
	}
	install := func(remove bool) string {
		t.Helper()
		if err := (options{agent: "codex", remove: remove}).install(); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(guide)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	first := install(false)
	if install(false) != first {
		t.Fatal("reinstall changed Codex instructions")
	}
	if strings.Contains(first, "sandbox_permissions=require_escalated") != (runtime.GOOS == "darwin") {
		t.Fatal("Herdr approval instructions must be scoped to macOS")
	}
	config, err := os.ReadFile(filepath.Join(dir, "config.toml"))
	if err != nil || strings.Contains(string(config), "unix_sockets") || exists(filepath.Join(dir, "rules")) {
		t.Fatalf("unexpected Codex permission changes: %v", err)
	}
	if install(true) != personal {
		t.Fatal("uninstall changed personal instructions")
	}
}
