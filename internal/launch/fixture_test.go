//go:build rkit_test

package launch

import (
	"path/filepath"
	"rkit/internal/config"
	"slices"
	"testing"
)

func TestAdapterFixtureLaunch(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RKIT_ROOT", root)
	t.Setenv("RKIT_FAKE_AGENT", "1")
	seats, err := config.Resolve("implementer", "", "fake", "sample", "", false)
	if err != nil || len(seats) != 1 || seats[0]["kind"] != "fake" || seats[0]["hooks_required"] != false {
		t.Fatalf("wrong route: %v %v", seats, err)
	}
	selected := map[string]any{"agent": seats[0]["kind"], "model": seats[0]["model"]}
	args, _, _, err := (launcher{}).native(selected)
	if err != nil || !slices.Equal(args, []string{"fake-agent", "--model", "sample"}) {
		t.Fatalf("bad launch: %q %v", args, err)
	}
	if _, _, _, err := (launcher{resume: "abc"}).native(selected); err == nil {
		t.Fatal("unsupported resume accepted")
	}
}
