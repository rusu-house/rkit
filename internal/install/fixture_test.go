//go:build rkit_test

package install

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAdapterFixtureLifecycle(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	t.Setenv("RKIT_FAKE_AGENT", "1")
	opts := options{agent: "fake"}
	if err := opts.install(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(home, ".fake/AGENTS.md")
	if body, err := os.ReadFile(file); err != nil || string(body) != instructions("interactive") {
		t.Fatal("missing fixture instructions", err)
	}
	for _, dir := range []string{".claude", ".codex", ".agents"} {
		if exists(filepath.Join(home, dir)) {
			t.Fatalf("installed unrelated host %s", dir)
		}
	}
	opts.remove = true
	if err := opts.install(); err != nil || exists(file) {
		t.Fatal("fixture removal failed", err)
	}
}
