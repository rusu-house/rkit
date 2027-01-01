//go:build rkit_test

package agent

import "os"

const Fake = "fake"

func init() {
	register(CLI{
		ID: Fake, Program: "fake-agent", Herdr: "pi",
		options: Launch.modelArgs,
		enabled: func() bool {
			_, ok := os.LookupEnv("RKIT_FAKE_AGENT")
			return ok
		},
	})
}
