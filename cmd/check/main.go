// Command check runs the Go development checks from the repository root.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"rkit/internal/check"
)

func main() {
	signal.Ignore(syscall.SIGPIPE)
	if dir, err := exec.Command("git", "--exec-path").Output(); err == nil {
		os.Setenv("PATH", strings.TrimSpace(string(dir))+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	// Tests mostly wait for the processes they start. More at once only adds
	// contention, and leaves no room for other work on the machine.
	if os.Getenv("GOMAXPROCS") == "" {
		os.Setenv("GOMAXPROCS", strconv.Itoa(max(2, runtime.NumCPU()/3)))
	}
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(check.Run(root, os.Args[1:], os.Stdout, os.Stderr))
}
