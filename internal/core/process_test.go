package core

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestEnvWithout(t *testing.T) {
	env := []string{"ROLE=one", "WORKER_ROLE=two", "DATA=ROLE=three", "ROLE=", "ID=4", "EMPTY="}
	want := []string{"WORKER_ROLE=two", "DATA=ROLE=three", "EMPTY="}
	if got := EnvWithout(env, "ROLE", "ID"); !slices.Equal(got, want) {
		t.Fatalf("filtered environment %q, want %q", got, want)
	}
}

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
	for _, target := range []int{cmd.Process.Pid, group} {
		outsider := exec.Command("sleep", "60")
		outsider.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: target}
		err := outsider.Start()
		if err == nil {
			_ = outsider.Process.Kill()
			_ = outsider.Wait()
		}
		if !errors.Is(err, syscall.EPERM) {
			t.Fatalf("joining group %d from outside the tree: %v, want EPERM", target, err)
		}
	}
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
}
