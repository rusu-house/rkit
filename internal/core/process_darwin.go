package core

import (
	"syscall"
	"unsafe"
)

func children(pid int) []int {
	var buf [1024]int32
	n, _, errno := syscall.Syscall6(syscall.SYS_PROC_INFO, 1, 6, uintptr(pid), 0, uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf))
	if errno != 0 {
		return nil
	}
	var pids []int
	for _, child := range buf[:min(int(n)/4, len(buf))] {
		pids = append(pids, int(child))
	}
	return pids
}
