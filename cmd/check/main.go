// Command check runs the Go development checks from the repository root.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	"rkit/internal/check"
)

func main() {
	signal.Ignore(syscall.SIGPIPE)
	if dir, err := exec.Command("git", "--exec-path").Output(); err == nil {
		os.Setenv("PATH", strings.TrimSpace(string(dir))+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(check.Run(root, os.Args[1:], os.Stdout, os.Stderr))
}
