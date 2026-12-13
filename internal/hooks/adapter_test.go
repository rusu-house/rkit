package hooks

import (
	"ai-harness/internal/adapter"
	"testing"
)

func TestAdapterHooks(t *testing.T) {
	seen := map[string]bool{}
	for _, cmd := range nativeCommands {
		if cmd.name == "" || cmd.run == nil || seen[cmd.name] {
			t.Fatalf("invalid command %q", cmd.name)
		}
		seen[cmd.name] = true
	}
	for _, id := range adapter.Native() {
		host := adapter.Lookup(id)
		if host.Ready != "" && !seen[host.Ready] {
			t.Errorf("missing readiness probe for %s", id)
		}
		if host.Learnings == nil {
			t.Errorf("missing learning directory for %s", id)
		}
	}
	t.Setenv("AI_HARNESS_HOOK_AGENT", "codex")
	test := object{"workspace_id": "ws", "agent": "codex", "pane_id": "w:p2"}
	other := object{"workspace_id": "ws", "agent": "claude", "pane_id": "w:p1"}
	if got := coordinator([]any{other, test}, "ws"); got["pane_id"] != "w:p2" {
		t.Errorf("wrong host selected: %v", got)
	}
}
