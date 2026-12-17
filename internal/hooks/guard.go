package hooks

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"rkit/internal/config"
	"rkit/internal/core"
	"rkit/internal/shell"
	"slices"
	"strconv"
	"strings"
)

const releaseAfter = 2

type object = map[string]any

func guard(event object, args []string) int {
	cmd := core.Str(core.Obj(event["tool_input"])["command"])
	if cmd == "" {
		return 0
	}
	push, ok := shell.ReadPush(cmd)
	if !ok {
		return stop("unreadable-push", "push", shell.UnreadablePush)
	}
	for _, rule := range guardRules {
		checked := cmd
		if rule.id == "pipe-to-shell" {
			checked = withoutResponseReaders(cmd)
		}
		if rule.pattern == nil && push != nil && push.Force || rule.pattern != nil && rule.pattern.MatchString(checked) {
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
	session := core.Str(event["session_id"])
	if discards(commands, cwd) {
		if code := stopRepeatable(session, cmd, "discard", "Command would discard worktree or branch changes."); code != 0 {
			return code
		}
	}
	if !slices.Contains(args, "--allow-delete") && deletes.MatchString(withoutScratchDeletes(commands)) && !sandboxed(event) {
		if code := stopRepeatable(session, cmd, "delete", "File deletion cannot be undone."); code != 0 {
			return code
		}
	}
	if push == nil {
		return 0
	}
	return guardPush(push, push.Tree(cwd))
}

// withoutResponseReaders drops pipes into Python code that only reads its input,
// so the rule against running a download does not match them.
func withoutResponseReaders(cmd string) string {
	cmd = strings.ReplaceAll(cmd, "\\\n", " ")
	return responseReader.ReplaceAllStringFunc(cmd, func(pipe string) string {
		code := readerImport.ReplaceAllString(quotedWord.ReplaceAllString(pipe, " "), " ")
		if runsCode.MatchString(code) {
			return pipe
		}
		return " " + responseReader.FindStringSubmatch(pipe)[1]
	})
}

// withoutScratchDeletes drops deletions of files the agent made for itself:
// a directory from mktemp in the same command, or files in its own scratchpad.
func withoutScratchDeletes(cmd string) string {
	cmd = withScratchPaths(cmd)
	for {
		m := scratchDelete.FindStringSubmatchIndex(cmd)
		if m == nil || slices.ContainsFunc(strings.Fields(cmd[m[4]:m[5]]), func(arg string) bool {
			name := strings.Trim(arg, `'"${}`)
			if strings.Contains(arg, "$") {
				return !temporary(cmd, name, m[0])
			}
			dir, err := filepath.EvalSymlinks(filepath.Dir(name))
			// A missing directory could become a link before the deletion runs.
			return err != nil || !scratchpad.MatchString(dir)
		}) {
			return cmd
		}
		cmd = cmd[:m[2]] + ":" + cmd[m[5]:]
	}
}

// withScratchPaths writes out the variables in a deletion that directly follows
// their assignments. Anything later may run in a shell that does not have them.
func withScratchPaths(cmd string) string {
	paths := map[string]string{}
	rest := cmd
	for {
		m := leadingAssignment.FindStringSubmatch(rest)
		if m == nil {
			break
		}
		rest = rest[len(m[0]):]
		paths[m[1]] = strings.Trim(m[2], `'"`)
	}
	m := scratchDelete.FindStringSubmatchIndex(rest)
	if m == nil || m[0] != 0 {
		return cmd
	}
	targets := os.Expand(rest[m[4]:m[5]], func(name string) string {
		if path := paths[name]; scratchPath.MatchString(path) {
			return path
		}
		return "$" + name
	})
	return cmd[:len(cmd)-len(rest)] + rest[:m[4]] + targets + rest[m[5]:]
}

// temporary reports whether the variable only ever holds the output of mktemp.
// One that is already set keeps its old value if the assignment does not run.
func temporary(cmd, name string, before int) bool {
	if _, set := os.LookupEnv(name); set {
		return false
	}
	changes := regexp.MustCompile(`\b`+name+`\+?=|\b(?:read|for)\b[^\n;&|]*\b`+name+`\b`).FindAllStringIndex(cmd, -1)
	made := regexp.MustCompile(`(?:^|;|\n|&&)\s*(?:(?:export|local)\s+)?` + name + `=(?:` + makesTemporary + `|"` + makesTemporary + `")[ \t]*(?:;|\n|&&|\|\||$)`).FindStringIndex(cmd)
	return len(changes) == 1 && made != nil && made[1] <= before+1
}

func stop(rule, target, reason string) int {
	core.ComponentFired("pre-bash-guard", rule, target, "on")
	fmt.Fprintln(os.Stderr, "Blocked:", reason)
	return 2
}

// stopRepeatable lets a deliberate retry of the same command through.
func stopRepeatable(session, cmd, rule, reason string) int {
	switch config.BashGuard.Mode() {
	case "off":
		return 0
	case "shadow":
		core.ComponentFired("pre-bash-guard", rule, rule, "shadow")
		return 0
	}
	key := rule + ":" + core.Digest(strings.TrimSpace(cmd))
	if blocks(session, key, false) >= releaseAfter {
		core.ComponentFired("pre-bash-guard", rule, rule, "released")
		return 0
	}
	blocks(session, key, true)
	return stop(rule, rule, fmt.Sprintf("%s If the user asked for exactly this, say why and run the same command again; after %d blocks of the same command in this session the guard lets it through.", reason, releaseAfter))
}

func guardPush(push *shell.Push, dir string) int {
	route := func(rule, reason string) int {
		advice := "Create a branch and open a PR."
		if core.Git(dir, "config", "--bool", "--get", "rkit.land") == "true" {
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
		switch pushedBranch(spec) {
		case "main", "master":
			return route("main-push", "Direct push to a protected branch")
		case "head":
			current = true
		}
	}
	if current {
		if branch := core.Git(dir, "branch", "--show-current"); branch == "main" || branch == "master" {
			return route("push-on-main", "Cannot push while on "+branch)
		}
	}
	return 0
}

func pushedBranch(spec string) string {
	src, dest, ok := strings.Cut(spec, ":")
	if !ok {
		dest = strings.TrimLeft(src, "+")
		if dest == "@" {
			dest = "HEAD"
		}
	}
	dest = strings.ToLower(strings.TrimLeft(dest, "+"))
	if path, ok := strings.CutPrefix(dest, "refs/heads/"); ok {
		return path
	}
	return strings.TrimPrefix(dest, "heads/")
}
func sandboxed(event object) bool {
	run := os.Getenv("RKIT_RUN_DIR")
	if run == "" || core.Obj(event["tool_input"])["dangerouslyDisableSandbox"] == true {
		return false
	}
	settings, err := core.Object(filepath.Join(run, ".role-settings.json"))
	sandbox := core.Obj(settings["sandbox"])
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
