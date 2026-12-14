package hooks

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/agents"
	"rkit/internal/config"
	"rkit/internal/core"
	"slices"
	"strconv"
	"strings"
)

const releaseAfter = 2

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
	cwd, ok := event["cwd"].(string)
	if !ok {
		cwd, _ = os.Getwd()
	}
	soft := func(rule, reason string) int {
		switch config.BashGuard.Mode() {
		case "off":
			return 0
		case "shadow":
			fired("pre-bash-guard", rule, rule, "shadow")
			return 0
		}
		key := fmt.Sprintf("%s:%x", rule, sha256.Sum256([]byte(strings.TrimSpace(cmd))))
		if blocks(str(event["session_id"]), key, false) >= releaseAfter {
			fired("pre-bash-guard", rule, rule, "released")
			return 0
		}
		blocks(str(event["session_id"]), key, true)
		return stop(rule, rule, fmt.Sprintf("%s If the user asked for exactly this, say why and run the same command again; after %d blocks of the same command in this session the guard lets it through.", reason, releaseAfter))
	}
	if discards(commands, cwd) {
		if code := soft("discard", "Command would discard worktree or branch changes."); code != 0 {
			return code
		}
	}
	if !slices.Contains(args, "--allow-delete") && deletes.MatchString(commands) && !sandboxed(event) {
		if code := soft("delete", "File deletion cannot be undone."); code != 0 {
			return code
		}
	}
	if push == nil {
		return 0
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

func blocks(session, rule string, add bool) int {
	if session == "" {
		return 0
	}
	path := filepath.Join(core.StateRoot(), "guard-blocks", fmt.Sprintf("%x", sha256.Sum256([]byte(session)))[:16]+".json")
	data, _ := core.Object(path)
	n, _ := strconv.Atoi(fmt.Sprint(data[rule]))
	if add {
		if data == nil {
			data = object{}
		}
		data[rule] = n + 1
		if os.MkdirAll(filepath.Dir(path), 0700) == nil {
			_ = core.AtomicJSON(path, data)
		}
	}
	return int(n)
}

func namedFiles(paths []string, cwd string) bool {
	if len(paths) == 0 || cwd == "" {
		return false
	}
	for _, p := range paths {
		p = strings.Trim(p, `'"`)
		if p == "" || p == "." || strings.ContainsAny(p, "*?[:\\$`~") || strings.HasPrefix(p, "-") {
			return false
		}
		info, err := os.Lstat(filepath.Join(cwd, p))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

func restorePaths(args string) []string {
	var paths []string
	fields := strings.Fields(args)
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		switch {
		case f == "-s" || f == "--source":
			i++
		case f == "--":
			return append(paths, fields[i+1:]...)
		case strings.HasPrefix(f, "-"):
		default:
			paths = append(paths, f)
		}
	}
	return paths
}

func discards(commands, cwd string) bool {
	for _, m := range gitOperation.FindAllStringSubmatch(commands, -1) {
		args := m[2]
		relocated := relocate.MatchString(m[0]) || indirect.MatchString(commands) || pathspecFile.MatchString(args)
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
			if loc := checkout.FindStringIndex(args); loc != nil && (relocated || !namedFiles(strings.Fields(args[loc[1]:]), cwd)) {
				return true
			}
		case "restore":
			if (!staged.MatchString(args) || worktree.MatchString(args)) && (relocated || !namedFiles(restorePaths(args), cwd)) {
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
