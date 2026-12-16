package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/shell"
	"strings"
)

// DeliveryCheck is a command that ship and land run, and where it came from.
type DeliveryCheck struct {
	Command string `json:"command"`
	Source  string `json:"source"`
}

func (c DeliveryCheck) Announce() {
	fmt.Fprintf(os.Stderr, "Check: %s (%s)\n", c.Command, c.Source)
}

// DeliveryChecks returns every check the target branch requires, followed by
// the caller's own: the --check values, or git config rkit.check without them.
// The task branch cannot drop a required check, and nothing is assumed.
func DeliveryChecks(cwd string, flags []string) ([]DeliveryCheck, error) {
	policy, p, err := projectPolicy(cwd)
	if err != nil {
		return nil, err
	}
	var checks []DeliveryCheck
	required := map[string]bool{}
	if p.mode == "enforce" {
		branch := strings.TrimPrefix(core.Str(policy["ref"]), "refs/remotes/")
		for _, command := range p.checks {
			checks = append(checks, DeliveryCheck{command, verificationFile + " on " + branch})
			required[commandKey(command)] = true
		}
	}
	own, source := flags, "--check"
	if len(own) == 0 {
		source = "git config rkit.check"
		out, err := core.GitOutput(cwd, "config", "-z", "--list")
		if err != nil {
			return nil, fmt.Errorf("Cannot read Git configuration: %w", err)
		}
		for _, entry := range strings.Split(string(out), "\x00") {
			if key, command, _ := strings.Cut(entry, "\n"); key == "rkit.check" {
				own = append(own, command)
			}
		}
	}
	if _, err := validateCommands(own); err != nil {
		return nil, fmt.Errorf("Invalid %s: %w", source, err)
	}
	for _, command := range own {
		if !required[commandKey(command)] {
			checks = append(checks, DeliveryCheck{command, source})
		}
	}
	if len(checks) == 0 {
		return nil, errors.New("No checks configured. Choose checks that cover what the repository's CI runs and pass each with --check 'COMMAND'. To keep one for this clone, use git config rkit.check 'COMMAND'. To require one for everyone, add it to " + verificationFile + " on the default branch.")
	}
	return checks, nil
}

// RequiredInputs refuses a worktree that changes a file the required checks
// depend on. The returned function repeats the comparison after a check has
// run. It avoids Git because a check can also replace the worktree's .git.
func RequiredInputs(cwd string) (func() error, error) {
	policy, p, err := projectPolicy(cwd)
	if err != nil {
		return nil, err
	}
	before := map[string]string{}
	if p.mode == "enforce" {
		if err := policyIssue(object{"policy": policy, "cwd": cwd}); err != nil {
			return nil, err
		}
		for _, path := range p.inputs {
			if before[path], err = inputContent(core.Str(policy["root"]), path); err != nil {
				return nil, err
			}
		}
	}
	return func() error {
		for path, want := range before {
			if got, err := inputContent(core.Str(policy["root"]), path); err != nil || got != want {
				return fmt.Errorf("A check changed verification input %s", path)
			}
		}
		return nil
	}, nil
}

func inputContent(root, path string) (string, error) {
	file := filepath.Join(root, path)
	info, err := os.Lstat(file)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || core.RealPath(file) != file {
		return "", fmt.Errorf("Verification input is not a regular file: %s", path)
	}
	data, err := os.ReadFile(file)
	return info.Mode().String() + string(data), err
}

func VerifyShip(head string, checks []DeliveryCheck) (string, error) {
	commands := make([]string, len(checks))
	for i, check := range checks {
		commands[i] = check.Command
	}
	dir, err := createSession("Verify "+head, nil, commands)
	if err != nil {
		return "", err
	}
	fmt.Fprintln(os.Stderr, "Verification:", dir)
	for _, check := range checks {
		check.Announce()
		argv, _ := shell.Words(check.Command)
		code, err := verify(dir, argv)
		if err != nil {
			return "", err
		}
		if code != 0 {
			return "", fmt.Errorf("Check failed (%d): %s", code, check.Command)
		}
	}
	_, err = Checkpoint(dir, map[string][]string{"--state": {"completed"}, "--actor": {"coordinator"}, "--summary": {"Delivery checks passed for " + head}})
	return dir, err
}

func CheckShip(dir string) error {
	r, err := Spec(dir)
	if err != nil {
		return err
	}
	s, err := Status(dir)
	if err != nil {
		return err
	}
	if s["state"] != "completed" {
		return fmt.Errorf("Verification is not complete: %s", dir)
	}
	return requireChecks(r, s)
}
