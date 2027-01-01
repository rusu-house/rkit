// Package launch starts the configured agent in the current terminal.
package launch

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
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

type object = map[string]any

const (
	agentFlag  = "--agent"
	configFlag = "--config"
	dryFlag    = "--dry-run"
	resumeFlag = "--resume"
	bindFlag   = "--bind-terminal"
)

var agents = strings.Join(agent.BuiltIn(), ", ")
var Launch = args.Topic{Name: "launch", Summary: "Start the configured agent directly", Forward: true,
	Values:   agentFlag + " " + configFlag + " " + resumeFlag,
	Switches: dryFlag + " " + bindFlag,
	Notes:    "Agents: " + agents + ". Use --dry-run to preview the command.\n--bind-terminal requires a local Herdr pane. Arguments after -- go to the agent.",
	Example:  `rkit launch --dry-run -- "Explain this repository"`,
}
var Resume = args.Topic{Name: "resume", Summary: "Resume a conversation by its agent session ID", Pos: "ID", Forward: true,
	Values:   agentFlag + " " + configFlag,
	Switches: Launch.Switches,
	Notes:    "Use the session ID from the agent that started the conversation. Select it with --agent if needed.\nTo inspect a saved work record, use rkit session show DIR.\nAgents: " + agents + ". Pass agent arguments after --.",
	Example:  `rkit resume "$session_id"`,
}
var Config = args.Topic{Name: "config", Summary: "Print active settings as JSON", Pos: "[orchestrator]",
	Notes:   "Use orchestrator to show only the main agent settings.",
	Example: "rkit config orchestrator",
}

func Run(name string, argv []string) int { return runCommand(name, argv, "") }

// FromMenu checks the same selection used to construct the actual command.
// Do not force --agent: that would discard the configured model and effort.
func FromMenu(confirmed string) int { return runCommand("launch", nil, confirmed) }

func runCommand(name string, argv []string, confirmed string) int {
	status, err := 2, error(nil)
	switch name {
	case "launch":
		status, err = launch(argv, confirmed)
	case "resume":
		status, err = launch(append([]string{resumeFlag}, argv...), "")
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
	a, err := Config.Parse(argv)
	if err != nil {
		return err
	}
	only := slices.Equal(a.Pos, []string{"orchestrator"})
	if len(a.Pos) > 0 && !only {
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
func (l launcher) command(selected object) ([]string, bool, error) {
	cli := agent.Lookup(core.Str(selected["agent"]))
	if cli.Program == "" {
		return nil, false, config.Require(selected["agent"])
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
				return nil, false, errors.New("Missing model name")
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
			return nil, false, errors.New("Missing model name")
		}
	}
	if l.resume != "" && cli.Resume == "" {
		return nil, false, fmt.Errorf("%s does not support session resume", cli.ID)
	}
	args := cli.Launch(agent.Launch{Model: model, Effort: effort, Session: l.resume, Local: local, Args: forwarded})
	return append([]string{cli.Program}, args...), local, nil
}

func launch(args []string, confirmed string) (int, error) {
	var l launcher
	if err := l.parse(args); err != nil {
		return 2, err
	}
	selected, err := l.selected(confirmed)
	if err != nil {
		return 2, err
	}
	argv, local, err := l.command(selected)
	if err != nil {
		return 2, err
	}
	if l.bind && !local {
		return 2, errors.New("--bind-terminal requires a local Herdr pane")
	}
	if l.dry {
		for i, word := range argv {
			argv[i] = shell.Quote(word)
		}
		fmt.Println(strings.Join(argv, " "))
		return 0, nil
	}
	env, err := l.environment(local)
	if err != nil {
		return 2, err
	}
	if code, err := checkReady(agent.Lookup(core.Str(selected["agent"])).Ready); code != 0 || err != nil {
		return code, err
	}
	exe, err := exec.LookPath(argv[0])
	if err != nil {
		return 2, err
	}
	return 2, fmt.Errorf("%s: %w", exe, syscall.Exec(exe, argv, env))
}

func (l launcher) selected(confirmed string) (object, error) {
	if err := config.SetExplicit(l.configs); err != nil {
		return nil, err
	}
	path, err := config.Path()
	if err != nil {
		return nil, err
	}
	if path != "" {
		if err := os.Setenv("RKIT_CONFIG", path); err != nil {
			return nil, err
		}
	}
	local, err := config.Load()
	if err != nil {
		return nil, err
	}
	selected := config.Orchestrator(local)
	if l.agent != nil {
		selected = object{"agent": *l.agent}
	}
	if confirmed != "" && selected["agent"] != confirmed {
		return nil, errors.New("起動設定が変わりました。もう一度 rkit で起動先を選んでください")
	}
	return selected, config.Require(selected["agent"])
}

// environment captures the shell before a daemon can detach. SessionStart
// supplies the actual conversation ID, which may differ from the resume argument.
func (l launcher) environment(local bool) ([]string, error) {
	remove := append([]string{"RKIT_HOOK_AGENT", "RKIT_PROJECT_DIR", "RKIT_LAUNCH_TERMINAL", "RKIT_CALLER_SESSION", "RKIT_LAZY_TERMINAL"}, agent.SessionKeys()...)
	var term object
	if l.bind || (local && l.resume != "" && origin.IsCoordinator()) {
		var err error
		term, err = origin.LaunchTerminal()
		if err != nil {
			if l.bind {
				return nil, err
			}
			fmt.Fprintln(os.Stderr, "Cannot verify the Herdr terminal. Resume from a Herdr pane to delegate.")
		}
	}
	if term == nil {
		env := core.EnvWithout(os.Environ(), remove...)
		if local {
			env = append(env, "RKIT_LAZY_TERMINAL=1")
		}
		return env, nil
	}
	data, err := core.EncodeJSON(term, false)
	if err != nil {
		return nil, err
	}
	remove = append(remove, "HERDR_PANE_ID", "HERDR_WORKSPACE_ID", "HERDR_TAB_ID")
	return append(core.EnvWithout(os.Environ(), remove...),
		"HERDR_PANE_ID="+core.Str(term["pane_id"]), "HERDR_WORKSPACE_ID="+core.Str(term["workspace_id"]),
		"HERDR_TAB_ID="+core.Str(term["tab_id"]), "RKIT_LAUNCH_TERMINAL="+strings.TrimSpace(string(data))), nil
}

func checkReady(check string) (int, error) {
	if check == "" {
		return 0, nil
	}
	self, err := os.Executable()
	if err != nil {
		return 2, err
	}
	cmd := exec.Command(self, check, "--local")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case !errors.As(err, &exit):
		return 2, err
	case exit.ExitCode() > 0:
		return exit.ExitCode(), nil
	}
	return 2, nil
}
