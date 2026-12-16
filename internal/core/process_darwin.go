package core

import (
	"syscall"
	"unsafe"
)

const procInfoCallListPIDs, procPPIDOnly = 1, 6

func children(pid int) []int {
	for size := 1024; ; size *= 2 {
		buf := make([]int32, size)
		n, _, errno := syscall.Syscall6(syscall.SYS_PROC_INFO, procInfoCallListPIDs, procPPIDOnly, uintptr(pid), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(4*size))
		if errno != 0 {
			return nil
		}
		if count := int(n) / 4; count < size {
			pids := make([]int, count)
			for i, child := range buf[:count] {
				pids[i] = int(child)
			}
			return pids
		}
	}
}
