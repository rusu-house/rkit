package agent

import (
	"cmp"
	"os"
	"path/filepath"
)

const Claude = "claude"

func init() {
	register(CLI{
		Title: "Claude Code", SandboxEnv: "CLAUDE_CODE_SANDBOXED", ProjectEnv: "CLAUDE_PROJECT_DIR",
		Learnings: func(home string) string {
			dir := cmp.Or(os.Getenv("CLAUDE_HOME"), filepath.Join(home, ".claude"))
			return filepath.Join(dir, "learnings")
		},
		ID: Claude, Program: Claude, Herdr: Claude,
		SessionEnv: "CLAUDE_CODE_SESSION_ID", Resume: "--resume", ChannelKey: "claude_channel",
		options: func(l Launch) []string {
			args := l.modelArgs()
			if l.Effort != "" {
				args = append(args, "--effort", l.Effort)
			}
			return args
		},
	})
}

// Keep the default independent of registration order.
func Default() string { return Claude }
