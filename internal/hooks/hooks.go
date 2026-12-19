// Package hooks implements the command-line entry points called by the hosts.
package hooks

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"rkit/internal/core"
	"slices"
	"strings"
)

func Run(name string, args []string) int {
	for _, cmd := range agentCommands {
		if name == cmd.name {
			return cmd.run(args)
		}
	}
	switch name {
	case "herdr-mark-pane":
		if err := markPane(args); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	case "herdr-label-workspace":
		all := slices.Contains(args, "--all")
		if err := labelWorkspace(all, !all || slices.Contains(args, "--apply")); err != nil && all {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
	case "signals-reclassify":
		code, err := reclassifyFile(args)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		return code
	case "stop-verify", "capture-failure":
		event := readEvent()
		switch name {
		case "capture-failure":
			if err := capture(event); err != nil {
				fmt.Fprintln(os.Stderr, "Cannot record signal:", err)
			}
		case "stop-verify":
			return verify(event)
		}
	default:
		return 2
	}
	return 0
}

func readEvent() object {
	data, _ := io.ReadAll(os.Stdin)
	raw, _ := core.DecodeJSON(data)
	return core.Obj(raw)
}

// BashGuard checks a command before it runs. Given the worktree and
// base branch of a new PR, reviewed explains what its review still needs.
func BashGuard(reviewed func(dir, base string) error) func(string, []string) int {
	return func(_ string, args []string) int {
		event := readEvent()
		if code := guard(event, args); code != 0 {
			return code
		}
		return guardPR(event, reviewed)
	}
}

func verify(event object) int {
	if event["stop_hook_active"] == true {
		return 0
	}
	program, advice := "./verify.sh", "Check the shebang and interpreter path."
	cmd := exec.Command(program)
	if s := os.Getenv("RKIT_VERIFY_CMD"); s != "" {
		program, advice = "sh for RKIT_VERIFY_CMD", "Check that sh is on PATH."
		cmd = exec.Command("sh", "-c", s)
	} else if info, err := os.Stat(program); err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return 0
	}
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err == nil {
		return 0
	} else if cmd.ProcessState == nil {
		fmt.Fprintf(os.Stderr, "Cannot start verification (%s): %v. %s\n", program, err, advice)
		return 2
	}
	fmt.Fprintln(os.Stderr, "Verification failed. Fix before finishing:")
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(out.String()+stderr.String(), "\r\n", "\n"), "\n"), "\n")
	fmt.Fprintln(os.Stderr, strings.Join(lines[max(0, len(lines)-30):], "\n"))
	return 2
}
