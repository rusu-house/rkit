package core

import (
	"bufio"
	"context"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestKillTreeOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "-c", "set -m; bash -c 'set -m; for i in {1..300}; do sleep 10 & echo $!; done; wait' & wait")
	KillTreeOnCancel(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(out)
	line, err := reader.ReadString('\n')
	child, convErr := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || convErr != nil {
		t.Fatal(line, err, convErr)
	}
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	group, err := syscall.Getpgid(child)
	if err != nil || group == cmd.Process.Pid {
		t.Fatal("child shares the parent's group", group, err)
	}
	outsider := exec.Command("sleep", "60")
	outsider.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: group}
	if err := outsider.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = outsider.Process.Kill() })
	for range 99 {
		if _, err := reader.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	closed := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, reader)
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("child in another process group survived")
	}
	_ = cmd.Wait()
	_ = outsider.Process.Signal(syscall.SIGTERM)
	_ = outsider.Wait()
	if status := outsider.ProcessState.Sys().(syscall.WaitStatus); status.Signal() != syscall.SIGTERM {
		t.Fatal("a process outside the tree was killed:", outsider.ProcessState)
	}
}
