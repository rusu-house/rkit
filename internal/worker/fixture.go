//go:build rkit_test

package worker

import "rkit/internal/agent"

func init() {
	workers.Register(agent.Fake, workerAdapter{permissions: func(l launch, _ string) ([]string, error) {
		return roleFlags(nil, l.role, "model", "role"), nil
	}})
}
