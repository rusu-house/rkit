package dispatch

import (
	"rkit/internal/agent"
	"testing"
)

func TestAdapterBindings(t *testing.T) {
	t.Setenv("RKIT_FAKE_AGENT", "1")
	for _, id := range agent.Names() {
		binding, err := hosts.Require(id)
		if err != nil || binding.notify == nil && agent.Lookup(id).ChannelKey != "" {
			t.Fatalf("missing dispatch adapter for %s: %v", id, err)
		}
	}
}
