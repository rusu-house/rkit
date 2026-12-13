package provider

import (
	"ai-harness/internal/adapter"
	"testing"
)

func TestAdapterBindings(t *testing.T) {
	t.Setenv("AI_HARNESS_FAKE_AGENT", "1")
	for _, id := range adapter.Names() {
		binding, err := advisors.Require(id)
		if err != nil || binding == nil {
			t.Fatalf("missing provider adapter for %s: %v", id, err)
		}
	}
}

func TestAdapterResume(t *testing.T) {
	for id, want := range map[string]string{"claude": "claude --resume abc", "codex": "codex resume abc", "fake": "", "unknown": ""} {
		if got := Reopen(id, "abc"); got != want {
			t.Errorf("%s: %q", id, got)
		}
	}
}
