package pr

import (
	"bytes"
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

func reviewedDiff(cwd, from, to string) ([]byte, error) {
	raw, err := landOutput(cwd, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "-U3", from, to, "--")
	if err != nil {
		return nil, err
	}
	return normalizeDiff(raw), nil
}

// Keep every byte of context and line endings. Hunk offsets can move, and
// only binary patches need the index line to identify their original bytes.
func normalizeDiff(raw []byte) []byte {
	var result bytes.Buffer
	lines := bytes.Split(raw, []byte("\n"))
	for len(lines) > 0 {
		end := 0
		binary := false
		for end < len(lines) {
			line := lines[end]
			if end > 0 && bytes.HasPrefix(line, []byte("diff --git ")) {
				break
			}
			if bytes.HasPrefix(line, []byte("Binary files ")) || bytes.HasPrefix(line, []byte("GIT binary patch")) {
				binary = true
			}
			end++
		}
		for _, line := range lines[:end] {
			switch {
			case bytes.HasPrefix(line, []byte("@@")):
				line = []byte("@@")
			case !binary && bytes.HasPrefix(line, []byte("index ")):
				continue
			}
			result.Write(line)
			result.WriteByte('\n')
		}
		lines = lines[end:]
	}
	return result.Bytes()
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
