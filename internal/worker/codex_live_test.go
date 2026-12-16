//go:build rkit_live_codex

package worker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/core"
	"strings"
	"testing"
	"time"
)

// Runs a real Codex session and may incur charges. Opt in explicitly:
// go test -tags rkit_live_codex ./internal/worker -run '^TestCodexReviewShell$' -count=1
func TestCodexReviewShell(t *testing.T) {
	dir := core.RealPath(t.TempDir())
	tree := filepath.Join(dir, "checkout")
	git := func(args ...string) *exec.Cmd {
		cmd := exec.Command("git", args...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		return cmd
	}
	if err := git("init", "--template=", "-q", tree).Run(); err != nil {
		t.Fatal(err)
	}
	// The prompt alone cannot supply the answer. The reviewer must read
	// the file from its private copy and compute its Git object ID.
	token, err := core.UUID()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "probe.txt"), []byte(token+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	want, err := git("-C", tree, "hash-object", "probe.txt").Output()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	route := object{"kind": "codex", "role": "reviewer", "write": false}
	w := object{"cwd": tree, "private_review_copy": true}
	got, err := RunNative(ctx, route, dir, core.RealPath("../.."), w,
		"Use the shell to run git hash-object probe.txt in this checkout. Return only the object ID. Do not edit files or delegate.")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(got) != strings.TrimSpace(string(want)) {
		t.Fatal("Codex did not return the expected Git object ID from the review checkout")
	}
}
