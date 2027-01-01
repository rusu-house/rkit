package agent

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const Pi = "pi"

func PiHome(home string) string {
	return cmp.Or(os.Getenv("PI_CODING_AGENT_DIR"), filepath.Join(home, ".pi/agent"))
}

func init() {
	register(CLI{ID: Pi, Program: Pi, Herdr: Pi, Title: "Pi", Resume: "--session", options: piOptions, SupportsEffortOff: true,
		Learnings: func(home string) string { return filepath.Join(PiHome(home), "rkit/learnings") },
	})
}

func piOptions(l Launch) []string {
	args := l.modelArgs()
	explicit := slices.ContainsFunc(l.flags(), func(arg string) bool {
		return arg == "--thinking" || strings.HasPrefix(arg, "--thinking=")
	})
	if l.Effort != "" && !explicit {
		args = append(args, "--thinking", l.Effort)
	}
	return args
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
	return append(args, piOptions(Launch{Model: model, Effort: effort})...), nil
}
