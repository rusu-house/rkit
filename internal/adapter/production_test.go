//go:build !harness_test

package adapter

import "testing"

func TestAdapterFixtureNotShipped(t *testing.T) {
	t.Setenv("AI_HARNESS_FAKE_AGENT", "1")
	if Lookup("fake").ID != "" {
		t.Fatal("production accepted the fixture")
	}
}
