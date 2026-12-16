// Package launch starts the configured agent in the current terminal.
package launch

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/agent"
	"rkit/internal/args"
	"rkit/internal/shell"
	"slices"
	"strings"
	"syscall"

	"rkit/internal/config"
	"rkit/internal/core"
	"rkit/internal/origin"
)

const (
	agentFlag  = "--agent"
	configFlag = "--config"
	dryFlag    = "--dry-run"
	resumeFlag = "--resume"
	bindFlag   = "--bind-terminal"
)

var agents = strings.Join(agent.BuiltIn(), ", ")
var Launch = args.Topic{Name: "launch", Summary: "Start the configured agent (default)", Forward: true,
	Values:   agentFlag + " " + configFlag + " " + resumeFlag,
	Switches: dryFlag + " " + bindFlag,
	Notes:    "Agents: " + agents + ". Use --dry-run to preview the command.\n--bind-terminal requires a local Herdr pane. Arguments after -- go to the agent.",
	Example:  `rkit launch --dry-run -- "Explain this repository"`,
}
var Resume = args.Topic{Name: "resume", Summary: "Resume an agent conversation by ID", Pos: "ID", Forward: true,
	Values:   agentFlag + " " + configFlag,
	Switches: Launch.Switches,
	Notes:    "Use the conversation ID from your agent. For a work directory use rkit session show DIR.\nAgents: " + agents + ". Pass agent arguments after --.",
	Example:  `rkit resume "$session_id" --dry-run`,
}
var Config = args.Topic{Name: "config", Summary: "Print active settings as JSON", Pos: "[orchestrator]",
	Notes:   "Use orchestrator to show only the main agent settings.",
	Example: "rkit config orchestrator",
}

func Run(name string, argv []string) int {
	status, err := 2, error(nil)
	switch name {
	case "launch":
		status, err = launch(argv)
	case "resume":
		status, err = launch(append([]string{resumeFlag}, argv...))
	case "config":
		if err = show(argv); err == nil {
			status = 0
		}
	default:
		err = fmt.Errorf("Unknown command: %s", name)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	return status
}

func show(argv []string) error {
	only := slices.Equal(argv, []string{"orchestrator"})
	if len(argv) > 0 && !only {
		return errors.New("Usage: rkit config [orchestrator]")
	}
	settings, err := config.Load()
	if err != nil {
		return err
	}
	if only {
		settings = config.Orchestrator(settings)
	}
	return core.PrintJSON(settings, false)
}

type launcher struct {
	dry, bind     bool
	agent         *string
	resume        string
	configs, rest []string
}

func (l *launcher) parse(args []string) error {
	for len(args) > 0 {
		a := args[0]
		args = args[1:]
		switch a {
		case "--":
			l.rest = append(l.rest, args...)
			return nil
		case configFlag, agentFlag:
			if len(args) == 0 {
				return fmt.Errorf("Missing value for %s", a)
			}
			if a == agentFlag {
				l.agent = &args[0]
			} else {
				l.configs = append(l.configs, args[0])
			}
			args = args[1:]
		case resumeFlag:
			if len(args) == 0 || args[0] == "" || strings.HasPrefix(args[0], "-") {
				return errors.New("--resume requires a session ID")
			}
			l.resume = args[0]
			args = args[1:]
		case dryFlag:
			l.dry = true
		case bindFlag:
			l.bind = true
		default:
			if s, ok := strings.CutPrefix(a, "--agent="); ok {
				l.agent = &s
			} else if s, ok := strings.CutPrefix(a, "--config="); ok {
				l.configs = append(l.configs, s)
			} else {
				l.rest = append(l.rest, a)
			}
		}
	}
	return nil
}
func (l launcher) native(selected map[string]any) ([]string, string, bool, error) {
	cli := agent.Lookup(core.Str(selected["agent"]))
	if cli.Program == "" {
		return nil, "", false, config.Require(selected["agent"])
	}
	model, effort := core.Str(selected["model"]), core.Str(selected["effort"])
	local := os.Getenv("HERDR_ENV") == "1"
	for _, arg := range l.rest {
		if arg == "--" {
			break
		}
		if arg == "--remote" || strings.HasPrefix(arg, "--remote=") {
			local = false
		}
	}
	var forwarded []string
	for i := 0; i < len(l.rest); i++ {
		a := l.rest[i]
		if a == "--" {
			forwarded = append(forwarded, l.rest[i:]...)
			break
		}
		switch {
		case a == "--model" || cli.ShortModel && a == "-m":
			i++
			if i >= len(l.rest) || strings.HasPrefix(l.rest[i], "-") {
				return nil, "", false, errors.New("Missing model name")
			}
			model = l.rest[i]
		case strings.HasPrefix(a, "--model="):
			model = a[8:]
		case cli.ShortModel && strings.HasPrefix(a, "-m"):
			model = strings.TrimLeft(a[2:], "=")
		default:
			forwarded = append(forwarded, a)
			continue
		}
		if model == "" {
			return nil, "", false, errors.New("Missing model name")
		}
	}
	if l.resume != "" && cli.Resume == "" {
		return nil, "", false, fmt.Errorf("%s does not support session resume", cli.ID)
	}
	args := cli.Launch(agent.Launch{Model: model, Effort: effort, Session: l.resume, Local: local, Args: forwarded})
	return append([]string{cli.Program}, args...), model, local, nil
}
func launch(args []string) (int, error) {
	var l launcher
	if err := l.parse(args); err != nil {
		return 2, err
	}
	if err := config.SetExplicit(l.configs); err != nil {
		return 2, err
	}
	path, err := config.Path()
	if err != nil {
		return 2, err
	}
	if path != "" {
		if err := os.Setenv("RKIT_CONFIG", path); err != nil {
			return 2, err
		}
	}
	local, err := config.Load()
	if err != nil {
		return 2, err
	}
	selected := config.Orchestrator(local)
	if l.agent != nil {
		selected = map[string]any{"agent": *l.agent}
	}
	if err := config.Require(selected["agent"]); err != nil {
		return 2, err
	}
	native, _, pane, err := l.native(selected)
	if err != nil {
		return 2, err
	}
	if l.bind && !pane {
		return 2, errors.New("--bind-terminal requires a local Herdr pane")
	}
	if l.dry {
		for i, word := range native {
			native[i] = shell.Quote(word)
		}
		fmt.Println(strings.Join(native, " "))
		return 0, nil
	}
	remove := []string{"RKIT_HOOK_AGENT", "RKIT_PROJECT_DIR", "RKIT_LAUNCH_TERMINAL", "RKIT_CALLER_SESSION", "RKIT_LAZY_TERMINAL"}
	remove = append(remove, agent.SessionKeys()...)
	// Capture the shell before a daemon can detach. SessionStart supplies
	// the actual conversation ID, which may differ from the resume argument.
	var term map[string]any
	if l.bind || (pane && l.resume != "" && origin.IsCoordinator()) {
		term, err = origin.LaunchTerminal()
		if err != nil {
			if l.bind {
				return 2, err
			}
			fmt.Fprintln(os.Stderr, "Cannot verify the Herdr terminal. Resume from a Herdr pane to delegate.")
		}
	}
	if term != nil {
		remove = append(remove, "HERDR_PANE_ID", "HERDR_WORKSPACE_ID", "HERDR_TAB_ID")
	}
	env := core.EnvWithout(remove...)
	if term != nil {
		data, err := core.EncodeJSON(term, false)
		if err != nil {
			return 2, err
		}
		env = append(env, "HERDR_PANE_ID="+core.Str(term["pane_id"]), "HERDR_WORKSPACE_ID="+core.Str(term["workspace_id"]),
			"HERDR_TAB_ID="+core.Str(term["tab_id"]), "RKIT_LAUNCH_TERMINAL="+strings.TrimSpace(string(data)))
	} else if pane {
		env = append(env, "RKIT_LAZY_TERMINAL=1")
	}
	program := native[0]
	if probe := agent.Lookup(core.Str(selected["agent"])).Ready; probe != "" {
		self, err := os.Executable()
		if err != nil {
			return 2, err
		}
		check := exec.Command(self, probe, "--local")
		check.Stdin, check.Stdout, check.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := check.Run(); err != nil {
			if e, ok := err.(*exec.ExitError); ok {
				if e.ExitCode() > 0 {
					return e.ExitCode(), nil
				}
				return 2, nil
			}
			return 2, err
		}
	}
	exe, err := exec.LookPath(program)
	if err != nil {
		for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
			if _, err := os.Stat(filepath.Join(dir, program)); err == nil {
				return 2, errors.New("Permission denied (os error 13)")
			}
		}
		return 2, fmt.Errorf("%s not found on PATH", program)
	}
	err = syscall.Exec(exe, native, env)
	if err == syscall.ENOENT {
		return 2, errors.New("No such file or directory (os error 2)")
	}
	return 2, err
}
