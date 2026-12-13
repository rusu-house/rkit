package hooks

import (
	"ai-harness/internal/adapter"
	"ai-harness/internal/agents"
)

// Keep native command names in CLI order. The shared hook handlers consume
// normalized events and never need to know which host sent them.
var nativeCommands = []struct {
	name string
	run  func([]string) int
}{
	{"codex-hook", codex},
	{adapter.Lookup(adapter.Codex).Ready, ready},
	{"claude-channel", agents.Channel},
}

func NativeCommands() []string {
	names := make([]string, 0, len(nativeCommands))
	for _, cmd := range nativeCommands {
		names = append(names, cmd.name)
	}
	return names
}
