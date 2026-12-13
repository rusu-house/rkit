package dispatch

import (
	"rkit/internal/adapter"
	"testing"
)

func TestAdapterBindings(t *testing.T) {
	t.Setenv("RKIT_FAKE_AGENT", "1")
	for _, id := range adapter.Names() {
		binding, err := hosts.Require(id)
		if err != nil || binding.notify == nil && adapter.Lookup(id).ChannelKey != "" {
			t.Fatalf("missing dispatch adapter for %s: %v", id, err)
		}
	}
}
