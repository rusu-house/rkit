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
	t.Setenv("RKIT_STATE_DIR", dir)
	t.Setenv("RKIT_CALLER_SESSION", "chat")
	for _, name := range []string{"RKIT_ROLE", "RKIT_RUN_DIR", "RKIT_ADVISOR"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("/usr/bin/true", filepath.Join(dir, "ps")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "herdr"), []byte("#!/bin/sh\necho \"$TEST_FAILURE\" >&2; exit 1\n"), 0700); err != nil {
		t.Fatal(err)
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
	t.Setenv("RKIT_ROLE", "reviewer")
	if _, err := Herdr("pane", "list"); err == nil || err.Error() != denied {
		t.Fatalf("worker was told to escalate: %v", err)
	}
}
