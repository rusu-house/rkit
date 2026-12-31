package core

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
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

// EnvWithout removes exact variable names in place from a fresh environment.
func EnvWithout(env []string, names ...string) []string {
	return slices.DeleteFunc(env, func(pair string) bool {
		name, _, _ := strings.Cut(pair, "=")
		return slices.Contains(names, name)
	})
}
