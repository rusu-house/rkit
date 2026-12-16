package core

import (
	"os"
	"os/exec"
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
	tree := []int{root}
	for i := 0; i < len(tree); i++ {
		tree = append(tree, children(tree[i])...)
	}
	err := syscall.Kill(-root, syscall.SIGKILL)
	for _, pid := range tree[1:] {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	return err
}
