package delivery

import (
	"ai-harness/internal/adapter"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"ai-harness/internal/config"
	"ai-harness/internal/core"
	"ai-harness/internal/origin"
)

// Match shell_words::join in the launch preview. Installed hooks also
// protect paths from brace and history expansion in interactive shells.
const shellSpecial = " \t\n|&;<>()$\x60\\\"'*?[#~=%"

func quoteWord(s, special string) string {
	if s != "" && !strings.ContainsAny(s, special) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func quote(s string) string { return quoteWord(s, shellSpecial+"\r!]{}") }

func launchPreview(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = quoteWord(a, shellSpecial)
	}
	return strings.Join(out, " ")
}

func withoutEnv(names ...string) []string {
	var env []string
envLoop:
	for _, item := range os.Environ() {
		for _, name := range names {
			if strings.HasPrefix(item, name+"=") {
				continue envLoop
			}
		}
		env = append(env, item)
	}
	return env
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
func (l launcher) native(selected object) ([]string, string, bool, error) {
	product := adapter.Lookup(str(selected["agent"]))
	if product.Program == "" {
		return nil, "", false, config.Require(selected["agent"])
	}
	model, effort := str(selected["model"]), str(selected["effort"])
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
		case a == "--model" || product.ShortModel && a == "-m":
			i++
			if i >= len(l.rest) || strings.HasPrefix(l.rest[i], "-") {
				return nil, "", false, errors.New("Missing model name")
			}
			model = l.rest[i]
		case strings.HasPrefix(a, "--model="):
			model = a[8:]
		case product.ShortModel && strings.HasPrefix(a, "-m"):
			model = strings.TrimLeft(a[2:], "=")
		default:
			forwarded = append(forwarded, a)
			continue
		}
		if model == "" {
			return nil, "", false, errors.New("Missing model name")
		}
	}
	if l.resume != "" && product.Resume == "" {
		return nil, "", false, fmt.Errorf("%s does not support session resume", product.ID)
	}
	args := product.Launch(adapter.Launch{Model: model, Effort: effort, Session: l.resume, Local: local, Args: forwarded})
	return append([]string{product.Program}, args...), model, local, nil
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
		if err := os.Setenv("AI_HARNESS_CONFIG", path); err != nil {
			return 2, err
		}
	}
	local, err := config.Load()
	if err != nil {
		return 2, err
	}
	selected := config.Orchestrator(local)
	if l.agent != nil {
		selected = object{"agent": *l.agent}
	}
	if err := config.Require(selected["agent"]); err != nil {
		return 2, err
	}
	native, model, pane, err := l.native(selected)
	if err != nil {
		return 2, err
	}
	if l.bind && !pane {
		return 2, errors.New("--bind-terminal requires a local Herdr pane")
	}
	if l.dry {
		fmt.Println(launchPreview(native))
		return 0, nil
	}
	remove := []string{"AI_HARNESS_HOOK_AGENT", "AI_HARNESS_PROJECT_DIR", "AI_HARNESS_LAUNCH_TERMINAL", "AI_HARNESS_CALLER_SESSION", "AI_HARNESS_LAZY_TERMINAL"}
	remove = append(remove, adapter.SessionKeys()...)
	// Capture the shell before a daemon can detach. SessionStart supplies
	// the actual conversation ID, which may differ from the resume argument.
	var term object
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
	env := withoutEnv(remove...)
	if term != nil {
		data, err := core.EncodeJSON(term, false)
		if err != nil {
			return 2, err
		}
		env = append(env, "HERDR_PANE_ID="+str(term["pane_id"]), "HERDR_WORKSPACE_ID="+str(term["workspace_id"]),
			"HERDR_TAB_ID="+str(term["tab_id"]), "AI_HARNESS_LAUNCH_TERMINAL="+strings.TrimSpace(string(data)))
	} else if pane {
		env = append(env, "AI_HARNESS_LAZY_TERMINAL=1")
	}
	program := native[0]
	if probe := adapter.Lookup(str(selected["agent"])).Ready; probe != "" {
		self, err := os.Executable()
		if err != nil {
			return 2, err
		}
		check := exec.Command(self, probe)
		if model != "" {
			check.Args = append(check.Args, model)
		}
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
			if exists(filepath.Join(dir, program)) {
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
