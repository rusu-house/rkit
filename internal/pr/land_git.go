package pr

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"unicode"
)

// Reads used by preflight share the ordinary Git configuration.
func gitText(cwd string, args ...string) (string, error) {
	output, err := exec.Command("git", append([]string{"-C", cwd}, args...)...).Output()
	text := strings.TrimSpace(string(output))
	if exit, ok := err.(*exec.ExitError); ok {
		return "", errors.New(cmp.Or(strings.TrimSpace(string(exit.Stderr)), text))
	}
	return text, err
}

// Land must never run hooks from the branch being checked.
func landCommand(cwd string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", append([]string{"-C", cwd, "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	return cmd
}

func landOutput(cwd string, args ...string) ([]byte, error) {
	output, err := landCommand(cwd, args...).Output()
	if exit, ok := err.(*exec.ExitError); ok {
		return nil, fmt.Errorf("git %s failed: %s", strings.Join(args, " "), strings.TrimSpace(string(exit.Stderr)))
	}
	return output, err
}

func landGit(cwd string, args ...string) (string, error) {
	out, err := landOutput(cwd, args...)
	return strings.TrimRightFunc(string(out), unicode.IsSpace), err
}

func pushMain(cwd, sha string) (moved bool, err error) {
	_, err = landCommand(cwd, "push", "--quiet", "origin", sha+":refs/heads/main").Output()
	exit, ok := err.(*exec.ExitError)
	if !ok {
		return false, err
	}
	reason := strings.TrimSpace(string(exit.Stderr))
	for _, mark := range []string{"non-fast-forward", "fetch first", "[rejected]", "stale info"} {
		if strings.Contains(reason, mark) {
			return true, nil
		}
	}
	return false, fmt.Errorf("Push to main failed: %s", reason)
}
