//go:build rkit_test

package agent

import "os"

const Fake = "fake"

func init() {
	register(CLI{
		ID: Fake, Program: "fake-agent", Herdr: "pi",
		Launch: func(l Launch) []string { return append(modelArgs(l.Model), l.Args...) },
		enabled: func() bool {
			_, ok := os.LookupEnv("RKIT_FAKE_AGENT")
			return ok
		},
	})
}
