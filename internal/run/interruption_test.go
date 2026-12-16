package run

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/testkit"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	testkit.Isolate()
	os.Exit(m.Run())
}

// Stop the sender after the inbox commit, while its notification is in flight.
// A retry with the same message key must not launch a second notification.
func TestInterruptedSend(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, "rkit")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/rkit").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	dir := filepath.Join(home, "runs", "test", "first")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	command := func(argv ...string) *exec.Cmd {
		c := exec.CommandContext(ctx, bin, argv...)
		c.Dir = home
		c.Env = []string{"HOME=" + home, "RKIT_ROOT=" + home, "PATH=" + home, "HERDR_ENV=1"}
		return c
	}
	for _, args := range [][]string{
		{"session", "init", dir, "--run-id", "first", "--kind", "test", "--objective", "verify", "--cwd", "/tmp"},
		{"session", "update", dir, "--state", "running", "--actor", "hook", "--summary", "started", "--expected-revision", "0", "--increment-attempt", "--worker-json", `{"name":"w","assignment_id":"a"}`},
	} {
		if out, err := command(args...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	marker := filepath.Join(home, "notifications")
	script := "#!/bin/sh\n[ \"$1\" = notification ] || exit 1\necho sent >> notifications\nexec /bin/sleep 1\n"
	herdr := filepath.Join(home, "herdr")
	testkit.Command(t, herdr, script)
	send := []string{"inbox", dir, "send", "--kind", "note", "--body", "ready", "--key", "only"}
	c := command(send...)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	for !core.IsFile(marker) {
		if ctx.Err() != nil {
			_ = c.Wait()
			t.Fatal("notification was never sent")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := c.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if c.Wait() == nil {
		t.Fatal("sender was not interrupted")
	}
	if out, err := command(send...).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	s, err := Status(dir)
	if err != nil || len(core.Array(s["inbox_messages"])) != 1 || rev(s) != 1 {
		t.Fatalf("status after restart: %v, %v", s, err)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "sent\n" {
		t.Fatalf("notices: %q, %v", data, err)
	}
}
