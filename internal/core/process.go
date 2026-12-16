package core

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

func KillTreeOnCancel(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		err := killTree(cmd.Process.Pid)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
}

func killTree(root int) error {
	_ = syscall.Kill(-root, syscall.SIGSTOP)
	tree := []int{root}
	for grown := true; grown; {
		grown = false
		for i := 0; i < len(tree); i++ {
			for _, child := range children(tree[i]) {
				if !slices.Contains(tree, child) && syscall.Kill(child, syscall.SIGSTOP) == nil {
					tree = append(tree, child)
					grown = true
				}
			}
		}
	}
	for i := len(tree) - 1; i > 0; i-- {
		_ = syscall.Kill(tree[i], syscall.SIGKILL)
	}
	return syscall.Kill(-root, syscall.SIGKILL)
}

func EnvWithout(names ...string) []string {
	return slices.DeleteFunc(os.Environ(), func(pair string) bool {
		name, _, _ := strings.Cut(pair, "=")
		return slices.Contains(names, name)
	})
}

// Git returns trimmed output, or "" when the command fails.
func Git(cwd string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", cwd}, args...)...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
