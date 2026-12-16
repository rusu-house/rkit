package run

import (
	"errors"
	"fmt"
	"os"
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
		if out, err := core.GitOutput(cwd, "config", "-z", "--get-all", "rkit.check"); err == nil && len(out) > 0 {
			own = strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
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
		return nil, errors.New("No checks configured. Add --check 'COMMAND', save one for this clone with git config rkit.check 'COMMAND', or require one for everyone in " + verificationFile + " on the default branch.")
	}
	return checks, nil
}

// RequiredInputs refuses a worktree that changes a file the required checks depend on.
func RequiredInputs(cwd string) error {
	policy, p, err := projectPolicy(cwd)
	if err != nil || p.mode != "enforce" {
		return err
	}
	return policyIssue(object{"policy": policy, "cwd": cwd})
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
