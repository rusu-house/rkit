package config

import (
	"ai-harness/internal/core"
	"strings"
	"testing"
)

func TestHashAndApprovalScope(t *testing.T) {
	h := object{"command": core.InstalledBin("/fixture") + " codex-hook", "statusMessage": Marker, "timeout": 300}
	events := object{"SessionStart": []any{object{"hooks": []any{h}}}}
	personal := "model = \"custom\"\r\n[hooks.state.\"/hooks:stop:0:0\"]\r\nenabled = false\r\n"
	updated, ok := UpdateTrust(personal, "/hooks", events, nil, func(object) bool { return true }, func(string) bool { return false })
	if !ok || !strings.HasPrefix(updated, personal) || !strings.HasSuffix(updated, "trusted_hash = \"sha256:82488e5ff0677cbf079c46b8554cca14c25440feded88fa89f72d8e3d8e9a566\"\r\n") {
		t.Fatal(updated)
	}
	for _, input := range []string{"hooks.state = {}\n", "[hooks]\n'state' = {}\n", "[[hooks]]\n", "x = \"not closed\n"} {
		got, ok := UpdateTrust(input, "/hooks", events, nil, func(object) bool { return true }, func(string) bool { return false })
		if ok || got != input {
			t.Fatalf("rewrote ambiguous TOML %q to %q", input, got)
		}
	}
}
