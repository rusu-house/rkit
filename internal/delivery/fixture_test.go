//go:build rkit_test

package delivery

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"rkit/internal/config"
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
	seats, err := config.Resolve("implementer", "", "fake", "sample", "", false)
	if err != nil || len(seats) != 1 || seats[0]["kind"] != "fake" || seats[0]["hooks_required"] != false {
		t.Fatalf("wrong route: %v %v", seats, err)
	}
	selected := object{"agent": seats[0]["kind"], "model": seats[0]["model"]}
	args, _, _, err := (launcher{}).native(selected)
	if err != nil || !slices.Equal(args, []string{"fake-agent", "--model", "sample"}) {
		t.Fatalf("bad launch: %q %v", args, err)
	}
	if _, _, _, err := (launcher{resume: "abc"}).native(selected); err == nil {
		t.Fatal("unsupported resume accepted")
	}
	opts.remove = true
	if err := opts.install(); err != nil || exists(file) {
		t.Fatal("fixture removal failed", err)
	}
}
