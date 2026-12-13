package agents

import (
	"ai-harness/internal/adapter"
	"testing"
)

func TestAdapterBindings(t *testing.T) {
	t.Setenv("AI_HARNESS_FAKE_AGENT", "1")
	for _, id := range adapter.Names() {
		binding, err := workers.Require(id)
		if err != nil || binding.permissions == nil {
			t.Fatalf("missing agents adapter for %s: %v", id, err)
		}
	}
}

func TestAdapterWorkerDoesNotFallBack(t *testing.T) {
	if _, err := PaneEnv("unknown", false); err == nil {
		t.Fatal("accepted unknown worker")
	}
	if _, err := WorkerArgs(object{"kind": "other"}, "", "", object{}); err == nil {
		t.Fatal("accepted unknown permissions")
	}
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	first, err := PaneEnv("claude", true)
	if err != nil || first["CLAUDE_CODE_SANDBOXED"] != "1" || first["CODEX_HOME"] != "" {
		t.Errorf("%v %v", first, err)
	}
	second, err := PaneEnv("codex", true)
	if err != nil || second["CLAUDE_CODE_SANDBOXED"] != "" || second["CODEX_HOME"] != home {
		t.Errorf("%v %v", second, err)
	}
}
