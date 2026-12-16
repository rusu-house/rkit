package hooks

import (
	"path/filepath"
	"regexp"
	"rkit/internal/core"
	"rkit/internal/shell"
	"slices"
	"strings"
)

func inboxCommand(event object, run, exe string) bool {
	input := core.Obj(event["tool_input"])
	if event["tool_name"] != "Bash" || core.Truth(input["run_in_background"]) {
		return false
	}
	words := shell.Foreground(core.Str(input["command"]))
	return len(words) >= 4 && words[0] == exe && words[1] == "inbox" && words[2] == core.RealPath(run) && slices.Contains([]string{"list", "pull", "ack", "send", "reply"}, words[3])
}

var attemptReport = regexp.MustCompile(`^attempts/[1-9][0-9]*/report\.md$`)
var runID = regexp.MustCompile(`^[0-9]+$`)

func ciPath(run, name string) bool {
	if strings.HasPrefix(name, "-") || slices.Contains(strings.Split(name, "/"), "..") {
		return false
	}
	root, err := filepath.Abs(run)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(name) {
		name = filepath.Join(root, name)
	}
	resolved, err := filepath.EvalSymlinks(name)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(root, resolved)
	if err != nil {
		return false
	}
	switch relative {
	case ".", "run.json", "status.json", "progress.md", "report.md", "pr-watch/latest.json":
		return true
	}
	return attemptReport.MatchString(relative)
}
func ghAllowed(argv []string, pr string) bool {
	if slices.Equal(argv, []string{"gh", "pr", "view", pr, "--json", "url,state,headRefName"}) {
		return true
	}
	parts := strings.Split(pr, "/")
	if len(parts) < 5 || len(argv) < 7 || !slices.Equal(argv[len(argv)-2:], []string{"--repo", strings.Join(parts[3:5], "/")}) {
		return false
	}
	cmd := argv[:len(argv)-2]
	if cmd[0] != "gh" || cmd[1] != "run" {
		return false
	}
	switch cmd[2] {
	case "view":
		if !runID.MatchString(cmd[3]) {
			return false
		}
		return len(cmd) == 5 && cmd[4] == "--log-failed" || len(cmd) == 6 && cmd[4] == "--json" && (cmd[5] == "headSha,attempt,conclusion" || cmd[5] == "attempt,conclusion")
	case "list":
		return len(cmd) == 5 && (cmd[3] == "--branch" || cmd[3] == "--commit") && !strings.HasPrefix(cmd[4], "-")
	}
	return false
}
func ciAllowed(event object, run string) bool {
	if event["tool_name"] == "update_plan" {
		return true
	}
	if event["tool_name"] != "Bash" || run == "" {
		return false
	}
	command := core.Str(core.Obj(event["tool_input"])["command"])
	if strings.ContainsAny(command, "\n\r`$;&|<>()") {
		return false
	}
	argv, ok := shell.Words(command)
	if !ok || len(argv) < 2 {
		return false
	}
	spec, err := core.Object(filepath.Join(run, "run.json"))
	if err != nil {
		return false
	}
	pr := core.Str(core.Obj(spec["trigger"])["pr_url"])
	if pr == "" {
		return false
	}
	switch argv[0] {
	case "ls", "cat":
		for _, name := range argv[1:] {
			if !ciPath(run, name) {
				return false
			}
		}
		return true
	default:
		return ghAllowed(argv, pr)
	}
}

const ciRefusal = "CI manager can only run approved GitHub reads"
