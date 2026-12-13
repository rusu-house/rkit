// Command check runs the Go development checks from the repository root.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"ai-harness/internal/check"
)

func main() {
	signal.Ignore(syscall.SIGPIPE)
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(check.Run(root, os.Args[1:], os.Stdout, os.Stderr))
}
