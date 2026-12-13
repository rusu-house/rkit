package adapter

import (
	"os"
	"path/filepath"
)

const Claude = "claude"
const resumeClaude = "--resume"

func init() {
	register(Product{
		Title: "Claude Code", SandboxEnv: "CLAUDE_CODE_SANDBOXED", ProjectEnv: "CLAUDE_PROJECT_DIR",
		Learnings: func(home string) string {
			dir := os.Getenv("CLAUDE_HOME")
			if dir == "" {
				dir = filepath.Join(home, ".claude")
			}
			return filepath.Join(dir, "learnings")
		},
		ID: Claude, Program: Claude, Herdr: Claude,
		SessionEnv: "CLAUDE_CODE_SESSION_ID", Resume: resumeClaude, ChannelKey: "claude_channel",
		Launch: func(l Launch) []string {
			args := modelArgs(l.Model)
			if l.Effort != "" {
				args = append(args, "--effort", l.Effort)
			}
			if l.Session != "" {
				args = append(args, resumeClaude, l.Session)
			}
			return append(args, l.Args...)
		},
	})
}

// Keep the default independent of registration order.
func Default() string { return Claude }
