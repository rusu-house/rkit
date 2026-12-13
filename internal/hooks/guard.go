package hooks

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/agents"
	"rkit/internal/core"
	"slices"
	"strings"
)

type object = map[string]any

func obj(v any) object { m, _ := v.(object); return m }
func str(v any) string { s, _ := v.(string); return s }
func git(cwd string, args ...string) string {
	data, err := exec.Command("git", append([]string{"-C", cwd}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}
func fired(component, rule, target, mode string) {
	_ = core.AppendEvent(core.StateRoot(), "component.fired", "hook", object{"component": component, "rule": rule, "target": core.Sanitize(target, 120), "mode": mode}, 0600)
}

func guard(event object, args []string) int {
	cmd := str(obj(event["tool_input"])["command"])
	if cmd == "" {
		return 0
	}
	stop := func(rule, target, reason string) int {
		fired("pre-bash-guard", rule, target, "on")
		fmt.Fprintln(os.Stderr, "Blocked:", reason)
		return 2
	}
	push, ok := agents.ReadPush(cmd)
	if !ok {
		return stop("unreadable-push", "push", agents.UnreadablePush)
	}
	for _, rule := range guardRules {
		if rule.pattern == nil && push != nil && push.Force || rule.pattern != nil && rule.pattern.MatchString(cmd) {
			return stop(rule.id, rule.operation, rule.reason)
		}
	}
	commands := withoutInertDocuments(cmd)
	if strings.Count(commands, "$(") > 40000 {
		fmt.Fprintln(os.Stderr, "Blocked: command too long to inspect. Pass long text via --body-file or -F.")
		return 2
	}
	if discards(commands) {
		return stop("discard", "discard", "Command would discard worktree or branch changes")
	}
	if !slices.Contains(args, "--allow-delete") && deletes.MatchString(commands) && !sandboxed(event) {
		return stop("delete", "delete", "File deletion is disabled here. Tell the user what needs removal and why.")
	}
	if push == nil {
		return 0
	}
	cwd, ok := event["cwd"].(string)
	if !ok {
		cwd, _ = os.Getwd()
	}
	dir := push.Tree(cwd)
	route := func(rule, reason string) int {
		advice := "Create a branch and open a PR."
		land := git(dir, "config", "--bool", "--get", "rkit.land")
		if land == "" {
			land = git(dir, "config", "--bool", "--get", "ai-harness.land")
		}
		if land == "true" {
			advice = "Use rkit land from the feature worktree."
		}
		return stop(rule, "push", reason+". "+advice)
	}
	if push.Bulk {
		return route("bulk-push", "Bulk push includes protected branches")
	}
	current := len(push.Operands) <= 1
	for i, spec := range push.Operands {
		if i == 0 {
			continue
		}
		src, dest, ok := strings.Cut(spec, ":")
		if !ok {
			dest = strings.TrimLeft(src, "+")
			if dest == "@" {
				dest = "HEAD"
			}
		}
		dest = strings.ToLower(strings.TrimLeft(dest, "+"))
		if path, ok := strings.CutPrefix(dest, "refs/heads/"); ok {
			dest = path
		} else {
			dest = strings.TrimPrefix(dest, "heads/")
		}
		switch dest {
		case "main", "master":
			return route("main-push", "Direct push to a protected branch")
		case "head":
			current = true
		}
	}
	if current {
		if branch := git(dir, "branch", "--show-current"); branch == "main" || branch == "master" {
			return route("push-on-main", "Cannot push while on "+branch)
		}
	}
	return 0
}
func sandboxed(event object) bool {
	run := os.Getenv("RKIT_RUN_DIR")
	if run == "" || obj(event["tool_input"])["dangerouslyDisableSandbox"] == true {
		return false
	}
	settings, err := core.Object(filepath.Join(run, ".role-settings.json"))
	sandbox := obj(settings["sandbox"])
	return err == nil && sandbox["enabled"] == true && sandbox["failIfUnavailable"] == true && sandbox["allowUnsandboxedCommands"] == false
}
func discards(commands string) bool {
	for _, m := range gitOperation.FindAllStringSubmatch(commands, -1) {
		args := m[2]
		switch strings.ToLower(m[1]) {
		case "clean":
			if !dryClean.MatchString(args) {
				return true
			}
		case "reset":
			if hard.MatchString(args) {
				return true
			}
		case "checkout":
			if checkout.MatchString(args) {
				return true
			}
		case "restore":
			if !staged.MatchString(args) || worktree.MatchString(args) {
				return true
			}
		case "branch":
			if deleteBranch.MatchString(args) || removeBranch.MatchString(args) && force.MatchString(args) {
				return true
			}
		case "worktree":
			if removeWorktree.MatchString(args) && force.MatchString(args) {
				return true
			}
		}
	}
	return false
}
