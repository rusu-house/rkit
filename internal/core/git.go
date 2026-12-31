package core

import (
	"cmp"
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var objectID = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// IsFullObjectID accepts the canonical lowercase Git SHA-1 and SHA-256 forms.
func IsFullObjectID(id string) bool { return objectID.MatchString(id) }

// Git returns trimmed output, or "" when the command fails.
func Git(cwd string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", cwd}, args...)...)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// GitOutput preserves raw output, including NUL separators and whitespace.
func GitOutput(dir string, argv ...string) ([]byte, error) {
	b, err := exec.Command("git", append([]string{"-C", dir}, argv...)...).Output()
	if e, ok := err.(*exec.ExitError); ok {
		return nil, fmt.Errorf("%s", strings.TrimSpace(string(e.Stderr)))
	}
	return b, err
}

var githubPushURL = regexp.MustCompile(`(?i)github\.com[:/]+([^/\s]+)/([^/\s]+?)(?:\.git)?/*$`)

// PushRepository returns the normalized GitHub owner/repo. Hooks use a
// time-limited query while review commands wait for Git to finish.
func PushRepository(cwd, remote, branch string, query func(string, ...string) string) string {
	if !strings.Contains(remote, "://") && !strings.Contains(remote, "@") {
		if remote == "" {
			for _, key := range []string{"branch." + branch + ".pushRemote", "remote.pushDefault", "branch." + branch + ".remote"} {
				remote = query(cwd, "config", "--get", key)
				if remote != "" {
					break
				}
			}
		}
		remote = query(cwd, "remote", "get-url", "--push", cmp.Or(remote, "origin"))
	}
	if match := githubPushURL.FindStringSubmatch(remote); match != nil {
		return strings.ToLower(match[1] + "/" + match[2])
	}
	return ""
}
