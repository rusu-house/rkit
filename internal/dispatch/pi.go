package dispatch

import "rkit/internal/agent"

func init() { hosts.Register(agent.Pi, host{}) }
