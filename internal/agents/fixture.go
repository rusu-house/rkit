//go:build rkit_test

package agents

import "rkit/internal/adapter"

func init() {
	workers.Register(adapter.Fake, workerAdapter{permissions: func(l launch, _ string) ([]string, error) {
		return roleFlags(nil, l.role, "model", "role"), nil
	}})
}
