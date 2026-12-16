package core

import (
	"os"
	"os/exec"
	"slices"
	"syscall"
)

func KillTreeOnCancel(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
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
	err := syscall.Kill(-root, syscall.SIGKILL)
	for _, pid := range tree[1:] {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	return err
}
