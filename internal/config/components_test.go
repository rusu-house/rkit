package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestComponentPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("RKIT_CONFIG", path)
	t.Setenv("RKIT_WORKER_REAP", "off")
	t.Setenv("RKIT_BASH_GUARD", "off")
	for _, test := range []struct{ input, reap, guard string }{
		{`{}`, "off", "off"},
		{`{"components":{}}`, "off", "off"},
		{`{"components":{"worker-reap":"on","bash-guard":"on"}}`, "on", "on"},
		{`{"components":{"worker-reap":"off"},"workers":false}`, "off", "off"},
		{`{"components":{"worker-reap":"shadow","bash-guard":"off"}}`, "on", "on"},
		{`{"components":{"review-gate":"off"}}`, "on", "on"},
		{`{"components":null}`, "on", "on"},
		{`!`, "on", "on"},
	} {
		if err := os.WriteFile(path, []byte(test.input), 0600); err != nil {
			t.Fatal(err)
		}
		if a, b := WorkerReap.Mode(), BashGuard.Mode(); a != test.reap || b != test.guard {
			t.Errorf("%s: %q %q", test.input, a, b)
		}
	}
}
