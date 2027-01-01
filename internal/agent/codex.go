package agent

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const Codex = "codex"
const CodexHookSeconds = 300

func CodexHome() (string, error) {
	if dir := os.Getenv("CODEX_HOME"); dir != "" {
		return dir, nil
	}
	const reason = "Cannot locate the Codex config directory (~/.codex): "
	home := os.Getenv("HOME")
	if home == "" {
		return "", errors.New(reason + "HOME is unset. Set it to an absolute path.")
	}
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf(reason+"Invalid HOME (%s). Set an absolute path.", home)
	}
	return filepath.Join(home, ".codex"), nil
}

func init() {
	register(CLI{
		Title: "Codex",
		// Allow the bridge and its child 30 seconds each for cleanup.
		StopCheckBudget: (CodexHookSeconds - 60) * time.Second,
		Learnings: func(home string) string {
			dir := cmp.Or(os.Getenv("CODEX_HOME"), filepath.Join(home, ".codex"))
			return filepath.Join(dir, "rkit/learnings")
		},
		ID: Codex, Program: Codex, Herdr: Codex,
		SessionEnv: "CODEX_THREAD_ID", Resume: "resume", Ready: "codex-ready",
		ShortModel: true,
		PaneArgs:   func() []string { return []string{"--no-daemon"} },
		options: func(l Launch) []string {
			args := l.modelArgs()
			if l.Effort != "" {
				args = append(args, "-c", "model_reasoning_effort=\""+l.Effort+"\"")
			}
			if l.Local && !slices.Contains(l.flags(), "--no-daemon") {
				args = append(args, "--no-daemon")
			}
			return append(args, "--enable", "hooks", "-s", "workspace-write", "-a", "on-request")
		},
	})
}
