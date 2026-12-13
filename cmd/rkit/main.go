// Command rkit launches agents and handles their lifecycle hooks.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	assets "rkit"
	"rkit/internal/advisor"
	"rkit/internal/args"
	"rkit/internal/delivery"
	"rkit/internal/dispatch"
	"rkit/internal/hooks"
	"rkit/internal/memory"
	"rkit/internal/pr"
	"rkit/internal/review"
	"rkit/internal/run"
	"rkit/internal/worker"
	"slices"
	"strings"
	"time"
)

type policy uint8

const (
	normal      policy = 0
	skipAdvisor policy = 1
	reportOnly  policy = 2
)

type command struct {
	name   string
	run    func(string, []string) int
	policy policy
	topic  *args.Topic
	group  string
}

func public(group string, t args.Topic, run func(string, []string) int) command {
	return command{name: t.Name, run: run, topic: &t, group: group}
}

func internal(name string, run func(string, []string) int, p policy) command {
	return command{name: name, run: run, policy: p}
}

const (
	workGroup         = "Conversations and work"
	coordinationGroup = "Coordination"
	reviewGroup       = "Review and delivery"
	setupGroup        = "Setup and maintenance"
)

func nativeCommands() []command {
	var list []command
	for _, name := range hooks.NativeCommands() {
		list = append(list, internal(name, hooks.Run, normal))
	}
	return list
}

// A failed notification must not block the caller. Enforcement hooks propagate
// failures so a broken guard cannot silently grant permission.
var commands = slices.Concat([]command{
	public(workGroup, delivery.Launch, delivery.Run),
	public(setupGroup, delivery.Setup, delivery.Run),
	public(setupGroup, delivery.Install, delivery.Run),
	public(setupGroup, delivery.Update, delivery.Run),
	public(setupGroup, delivery.Uninstall, delivery.Run),
	internal("post-edit-format", hooks.Run, reportOnly),
	internal("pre-bash-guard", hooks.Run, normal),
	internal("pr-explain-nudge", hooks.Run, skipAdvisor|reportOnly),
	internal("stop-verify", hooks.Run, skipAdvisor|reportOnly),
	internal("statusline", showStatus, normal),
	internal("herdr-mark-pane", hooks.Run, skipAdvisor|reportOnly),
	internal("herdr-label-workspace", hooks.Run, skipAdvisor),
	internal("memory-failure", hooks.Run, skipAdvisor|reportOnly),
	internal("capture-failure", hooks.Run, skipAdvisor|reportOnly),
	internal("capture-correction", hooks.Run, skipAdvisor|reportOnly),
	internal("signals-reclassify", hooks.Run, normal),
	internal("session-start-nudge", hooks.Run, skipAdvisor|reportOnly),
	internal("run-state", run.Run, normal),
	internal("run-inbox", run.Run, normal),
	internal("worker-guide", run.Run, normal),
	internal("run-lifecycle", run.Run, skipAdvisor|reportOnly),
	internal("stop-run-guard", run.Run, skipAdvisor|reportOnly),
	internal("dispatch-worker", dispatch.Run, normal),
	internal("herdr-layout", dispatch.Run, normal),
	internal("rkit-config", delivery.Run, normal),
}, nativeCommands(), []command{
	public(coordinationGroup, advisor.Advisor, advisor.Run),
	internal("advisor-hook", advisor.Run, skipAdvisor|reportOnly),
	internal("mcp-read-gate", worker.Run, normal),
	internal("worker-write-gate", worker.Run, normal),
	internal("worker-tools", worker.Run, normal),
	public(reviewGroup, pr.Land, pr.Run),
	internal("review-gate", review.Run, normal),
	internal("post-pr-created", pr.Run, skipAdvisor|reportOnly),
	internal("resume-runs", pr.Run, skipAdvisor|reportOnly),
	internal("pr-watch", pr.Run, normal),
	// Keep the existing command order for tooling that enumerates hooks.
	public(workGroup, delivery.Resume, delivery.Run),
	public(workGroup, delivery.Config, delivery.Run),
	public(workGroup, run.Session, run.Run),
	public(coordinationGroup, run.Inbox, run.Run),
	public(coordinationGroup, dispatch.Worker, dispatch.Run),
	public(reviewGroup, review.ReviewCLI, review.Run),
	public(reviewGroup, pr.PR, pr.Run),
	public(coordinationGroup, dispatch.Layout, dispatch.Run),
	public(setupGroup, args.Topic{
		Name: "doctor", Summary: hooks.DoctorSummary, Values: "--model",
		Notes:   "Runs a live check in a temporary directory. This uses model tokens. Normal launch checks local settings only.",
		Example: "rkit doctor",
	}, hooks.Doctor),
	public(workGroup, memory.Topic, memory.Run),
})

func lookup(name string) command {
	for _, c := range commands {
		if c.name == name {
			return c
		}
	}
	return command{}
}

func names(separator string) string {
	names := make([]string, len(commands))
	for i, c := range commands {
		names[i] = c.name
	}
	return strings.Join(names, separator)
}

func overview() string {
	var b strings.Builder
	b.WriteString(`Rusu Kit — launch agents, track work and review changes.
Usage: rkit [COMMAND] [options] [-- AGENT_ARGS...]

Run rkit without a command to start the configured agent.
`)
	for _, group := range []string{workGroup, coordinationGroup, reviewGroup, setupGroup} {
		fmt.Fprintf(&b, "\n%s:\n", group)
		for _, c := range commands {
			if c.group == group {
				fmt.Fprintf(&b, "  %-12s %s\n", c.name, c.topic.Summary)
			}
		}
	}
	b.WriteString(`
Examples:
  rkit --dry-run
  rkit session new "Trace a login failure"
  rkit worker --help
  rkit worker exec --help
  rkit pr ship --help

Use -h or --help at any level. Use --version to print the installed version.
`)
	return b.String()
}

func showStatus(_ string, _ []string) int { statusline(os.Stdin, os.Stdout, time.Now); return 0 }

func configureRoot() error {
	if _, ok := os.LookupEnv("RKIT_ROOT"); ok {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	build := filepath.Dir(filepath.Dir(exe))
	root := filepath.Dir(build)
	file := func(p string) bool { s, e := os.Stat(filepath.Join(root, p)); return e == nil && s.Mode().IsRegular() }
	if filepath.Base(build) == "target" && file("go.mod") && file("shared/agents/worker-roles.json") {
		return os.Setenv("RKIT_ROOT", root)
	}
	home := os.Getenv("HOME")
	if home == "" {
		return fmt.Errorf("HOME is unset. Set it to an absolute path.")
	}
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		data = filepath.Join(home, ".local/share")
	}
	return os.Setenv("RKIT_ROOT", filepath.Join(data, "rkit"))
}

func main() { os.Exit(execute(os.Args[1:])) }

func execute(argv []string) int {
	if len(argv) > 0 && strings.HasPrefix(argv[0], "-") && args.WantsHelp(argv) {
		fmt.Print(overview())
		return 0
	}
	name, rest := "launch", argv
	if len(argv) > 0 {
		name, rest = argv[0], argv[1:]
	}
	cmd := lookup(name)
	if name == "worker-guide" && args.WantsHelp(rest) {
		fmt.Print(dispatch.Worker.Help([]string{"guide"}))
		return 0
	}
	if cmd.topic != nil && args.WantsHelp(rest) {
		fmt.Print(cmd.topic.Help(rest))
		return 0
	}
	// Keep the resume hook's exclusions. Only explicit restore restarts monitors.
	if name == "session" && (len(rest) == 0 || rest[0] == "list" || rest[0] == "restore") {
		cmd.run, cmd.policy = pr.Run, skipAdvisor
	}
	if err := configureRoot(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if cmd.policy&reportOnly != 0 {
			return 0
		}
		return 2
	}
	switch name {
	case "--list-commands":
		fmt.Println(names("\n"))
		return 0
	case "--version", "-V":
		fmt.Println("rkit", assets.Version)
		return 0
	}
	if strings.HasPrefix(name, "-") {
		cmd, rest = lookup("launch"), argv
	}
	if cmd.name == "" {
		fmt.Fprintln(os.Stderr, "Unknown command:", name)
		return 2
	}
	if _, ok := os.LookupEnv("RKIT_ADVISOR"); ok && cmd.policy&skipAdvisor != 0 {
		return 0
	}
	return cmd.run(cmd.name, rest)
}

func git(dir string, args ...string) ([]byte, error) {
	return exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
}
