package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestComponentPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("AI_HARNESS_CONFIG", path)
	t.Setenv("AI_HARNESS_WORKER_REAP", "off")
	t.Setenv("AI_HARNESS_REVIEW_GATE", "0")
	for _, test := range []struct{ input, reap, review string }{
		{`{}`, "off", "off"},
		{`{"components":{"worker-reap":"on","review-gate":"shadow"}}`, "on", "shadow"},
		{`{"components":{"worker-reap":"off"},"workers":false}`, "off", "off"},
		{`{"components":{"worker-reap":"shadow","review-gate":"off"}}`, "on", "on"},
		{`{"components":{"unknown":"off"}}`, "on", "on"},
		{`{"components":null}`, "on", "on"},
		{`!`, "on", "on"},
	} {
		if err := os.WriteFile(path, []byte(test.input), 0600); err != nil {
			t.Fatal(err)
		}
		if a, b := WorkerReap.Mode(), ReviewGate.Mode(); a != test.reap || b != test.review {
			t.Errorf("%s: %q %q", test.input, a, b)
		}
	}
}
