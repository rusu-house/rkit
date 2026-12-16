package run

import (
	"fmt"
	"os"
	"rkit/internal/core"
	"rkit/internal/shell"
)

// Never execute a command supplied only by a repository policy. The caller
// explicitly authorizes each command, and the target policy can require more.
func VerifyDelivery(head string, checks []string) (string, error) {
	if len(checks) == 0 {
		checks = []string{"make check"}
	}
	dir, err := createSession("Verify "+head, nil, checks)
	if err != nil {
		return "", err
	}
	fmt.Fprintln(os.Stderr, "Verification:", dir)
	r, err := Spec(dir)
	if err != nil {
		return "", err
	}
	explicit, err := validateCommands(checks)
	if err != nil {
		return "", err
	}
	for _, raw := range core.Array(r["checks"]) {
		key := core.Str(raw)
		if requiredCheck(core.Obj(r["policy"]), key) && !explicit[commandKey(key)] {
			return "", fmt.Errorf("Include the required command with --check %q", key)
		}
	}
	for _, check := range checks {
		argv, _ := shell.Words(check)
		code, err := verify(dir, argv)
		if err != nil {
			return "", err
		}
		if code != 0 {
			return "", fmt.Errorf("Check failed (%d): %s", code, check)
		}
	}
	_, err = Checkpoint(dir, map[string][]string{"--state": {"completed"}, "--actor": {"coordinator"}, "--summary": {"Delivery checks passed for " + head}})
	return dir, err
}

func CheckDelivery(dir string) error {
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
