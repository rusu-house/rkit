//go:build rkit_test

package dispatch

import "rkit/internal/agent"

func init() { hosts.Register(agent.Fake, host{workingReceipt: true}) }
