package hooks

import (
	"ai-harness/internal/agents"
	"ai-harness/internal/core"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

func inboxCommand(event object, run, exe string) bool {
	input := obj(event["tool_input"])
	if event["tool_name"] != "Bash" || truth(input["run_in_background"]) {
		return false
	}
	words := agents.Foreground(str(input["command"]))
	return len(words) >= 4 && words[0] == exe && (words[1] == "inbox" || words[1] == "run-inbox") && words[2] == realPath(run) && slices.Contains([]string{"list", "pull", "ack", "send", "reply"}, words[3])
}
func watchAllowed(args []string, pr string) bool {
	if len(args) < 3 || (args[0] != "pr" && args[0] != "pr-watch") || args[1] != "watch" || args[2] != pr {
		return false
	}
	for i := 3; i < len(args); i++ {
		name, value, ok := strings.Cut(args[i], "=")
		if !ok {
			i++
			if i == len(args) {
				return false
			}
			value = args[i]
		}
		n, err := strconv.ParseFloat(value, 64)
		if err != nil || !(name == "--timeout" && n >= 1 && n <= 600 || name == "--interval" && n >= 10 && n <= 300) {
			return false
		}
	}
	return true
}

var attemptReport = regexp.MustCompile(`^attempts/[1-9][0-9]*/report\.md$`)
var runID = regexp.MustCompile(`^[0-9]+$`)

func ciPath(run, name string, nativeWatch bool) bool {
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
	case ".", "run.json", "status.json", "progress.md", "report.md":
		return true
	case "pr-watch/latest.json":
		return nativeWatch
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
func ciAllowed(event object, run, exe string) bool {
	if event["tool_name"] == "update_plan" {
		return true
	}
	if event["tool_name"] != "Bash" || run == "" {
		return false
	}
	command := str(obj(event["tool_input"])["command"])
	if strings.ContainsAny(command, "\n\r`$;&|<>()") {
		return false
	}
	argv, ok := agents.Words(command)
	if !ok || len(argv) < 2 {
		return false
	}
	spec, err := core.Object(filepath.Join(run, "run.json"))
	if err != nil {
		return false
	}
	trigger := obj(spec["trigger"])
	pr := str(trigger["pr_url"])
	if pr == "" {
		return false
	}
	switch argv[0] {
	case "ls", "cat":
		for _, name := range argv[1:] {
			if !ciPath(run, name, trigger["native_watch"] == true) {
				return false
			}
		}
		return true
	case exe:
		return watchAllowed(argv[1:], pr) || (argv[1] == "pr" || argv[1] == "pr-watch") && slices.Equal(argv[2:], []string{"threads", pr, "--unreplied"})
	default:
		return ghAllowed(argv, pr)
	}
}
func ciRefusal(event object, run, exe string) string {
	const refusal = "CI manager can only run approved GitHub reads and the PR watcher"
	input := obj(event["tool_input"])
	if run == "" || event["tool_name"] != "Bash" || truth(input["run_in_background"]) {
		return refusal
	}
	words := agents.Foreground(str(input["command"]))
	if len(words) > 0 && (filepath.Base(words[0]) == "python3" || filepath.Base(words[0]) == "python") {
		words = words[1:]
	}
	if len(words) < 2 || filepath.Base(words[0]) != "pr_watch.py" || (words[1] != "watch" && words[1] != "threads") {
		return refusal
	}
	spec, err := core.Object(filepath.Join(run, "run.json"))
	if err != nil {
		return refusal
	}
	pr := str(obj(spec["trigger"])["pr_url"])
	if pr == "" {
		return refusal
	}
	cmd := exe + " pr " + words[1] + " " + pr
	if words[1] == "threads" {
		cmd += " --unreplied"
	}
	return "Use the installed watcher: " + cmd
}
