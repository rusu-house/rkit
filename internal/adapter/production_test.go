//go:build !rkit_test

package adapter

import "testing"

func TestAdapterFixtureNotShipped(t *testing.T) {
	t.Setenv("RKIT_FAKE_AGENT", "1")
	if Lookup("fake").ID != "" {
		t.Fatal("production accepted the fixture")
	}
}
