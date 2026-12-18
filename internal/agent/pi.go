package agent

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const Pi = "pi"

func PiHome(home string) string {
	return cmp.Or(os.Getenv("PI_CODING_AGENT_DIR"), filepath.Join(home, ".pi/agent"))
}

func init() {
	register(CLI{ID: Pi, Program: Pi, Herdr: Pi, Title: "Pi", Resume: "--session", Launch: piArgs, SupportsEffortOff: true, RequiresInlineDiff: true,
		Learnings: func(home string) string { return filepath.Join(PiHome(home), "rkit/learnings") },
	})
}

func piArgs(l Launch) []string {
	args := modelArgs(l.Model)
	explicit := l.HasFlag("--thinking")
	for _, a := range l.Args {
		if a == "--" {
			break
		}
		explicit = explicit || strings.HasPrefix(a, "--thinking=")
	}
	if l.Effort != "" && !explicit {
		args = append(args, "--thinking", l.Effort)
	}
	if l.Session != "" {
		args = append(args, "--session", l.Session)
	}
	return append(args, l.Args...)
}

// Pi's built-in file tools are not confined to the working directory. Never
// expose them (or project extensions) to unattended prompts.
func PiBatch(model, effort string) ([]string, error) {
	for _, value := range []string{model, effort} {
		if strings.HasPrefix(value, "-") || strings.HasPrefix(value, "@") {
			return nil, errors.New("Invalid Pi model or thinking level")
		}
	}
	args := []string{"--print", "--offline", "--no-tools", "--no-extensions", "--no-mcp", "--no-skills", "--no-prompt-templates", "--no-context-files", "--no-themes"}
	return append(args, piArgs(Launch{Model: model, Effort: effort})...), nil
}
