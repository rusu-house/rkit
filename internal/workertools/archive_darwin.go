package workertools

import (
	"bytes"
	"errors"
	"os"
	"syscall"
	"unsafe"
)

func openedPath(f *os.File) (string, error) {
	// F_GETPATH writes a NUL-terminated name of at most MAXPATHLEN bytes.
	var buf [1024]byte
	_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_GETPATH, uintptr(unsafe.Pointer(&buf[0])))
	if n := bytes.IndexByte(buf[:], 0); errno == 0 && n >= 0 {
		return string(buf[:n]), nil
	}
	return "", errors.New("the archive's location could not be read")
}
