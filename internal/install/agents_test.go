package install

import (
	"path/filepath"
	"rkit/internal/agent"
	"slices"
	"strings"
	"testing"
)

func TestAdapterInstall(t *testing.T) {
	t.Setenv("RKIT_FAKE_AGENT", "1")
	for _, id := range agent.Names() {
		target, err := installers.Require(id)
		if err != nil || target.apply == nil || target.block == (marks{}) {
			t.Fatalf("missing installer for %s: %v", id, err)
		}
	}
	for _, bad := range [][]string{nil, {"codex", "codex"}, {"unknown"}, {"all"}, {"generic"}} {
		if _, err := selectedAgents(bad); err == nil {
			t.Errorf("accepted invalid profile %v", bad)
		}
	}
	ids, err := (options{agent: "claude,codex"}).kinds()
	if err != nil || !slices.Equal(ids, []string{"claude", "codex"}) {
		t.Fatalf("update changed the installed set: %v %v", ids, err)
	}
}

func TestAdapterProfiles(t *testing.T) {
	examples, err := filepath.Abs("../../examples")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"codex": "codex", "claude": "claude", "mixed": "claude codex", "pi": "pi"} {
		t.Setenv("RKIT_CONFIG", filepath.Join(examples, name+".json"))
		kinds, err := (options{agent: "configured"}).kinds()
		if err != nil || strings.Join(kinds, " ") != want {
			t.Errorf("%s: %v %v", name, kinds, err)
		}
	}
}
