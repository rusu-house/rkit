package origin

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestHerdrApproval(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("HERDR_ENV", "1")
	t.Setenv("AI_HARNESS_STATE_DIR", dir)
	t.Setenv("AI_HARNESS_CALLER_SESSION", "chat")
	for _, name := range []string{"AI_HARNESS_ROLE", "AI_HARNESS_RUN_DIR", "AI_HARNESS_ADVISOR"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	for name, command := range map[string]string{
		"ps":    "echo \"$PPID 1\"",
		"herdr": "echo \"$TEST_FAILURE\" >&2; exit 1",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+command+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	const denied = `Error: Os { code: 1, kind: PermissionDenied, message: "Operation not permitted" }`
	t.Setenv("TEST_FAILURE", denied)
	if _, err := SessionOrigin(); !errors.Is(err, errHerdrAccess) || HasSessionBinding() {
		t.Fatalf("expected approval request without a new binding, got %v", err)
	}
	t.Setenv("TEST_FAILURE", "pane_not_found")
	if _, err := Herdr("pane", "list"); err == nil || err.Error() != "pane_not_found" {
		t.Fatalf("lost original failure: %v", err)
	}
	t.Setenv("TEST_FAILURE", denied)
	t.Setenv("AI_HARNESS_ROLE", "reviewer")
	if _, err := Herdr("pane", "list"); err == nil || err.Error() != denied {
		t.Fatalf("worker was told to escalate: %v", err)
	}
}
