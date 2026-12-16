package hooks

import (
	"rkit/internal/agent"
	"rkit/internal/worker"
)

// Commands called by one agent only, in CLI order. The shared hook handlers consume
// normalized events and never need to know which host sent them.
var agentCommands = []struct {
	name string
	run  func([]string) int
}{
	{"codex-hook", codex},
	{agent.Lookup(agent.Codex).Ready, ready},
	{"claude-channel", worker.Channel},
}

func AgentCommands() []string {
	names := make([]string, 0, len(agentCommands))
	for _, cmd := range agentCommands {
		names = append(names, cmd.name)
	}
	return names
}
