package adapter

import (
	"os"
	"path/filepath"
)

const Codex = "codex"
const resumeCodex = "resume"

func init() {
	register(Product{
		Title: "Codex",
		Learnings: func(home string) string {
			dir := os.Getenv("CODEX_HOME")
			if dir == "" {
				dir = filepath.Join(home, ".codex")
			}
			return filepath.Join(dir, "ai-harness/learnings")
		},
		ID: Codex, Program: Codex, Herdr: Codex,
		SessionEnv: "CODEX_THREAD_ID", Resume: resumeCodex, Ready: "codex-ready",
		ShortModel: true,
		PaneArgs:   func() []string { return []string{"--no-daemon"} },
		Launch: func(l Launch) []string {
			args := modelArgs(l.Model)
			if l.Effort != "" {
				args = append(args, "-c", "model_reasoning_effort=\""+l.Effort+"\"")
			}
			if l.Local && !l.HasFlag("--no-daemon") {
				args = append(args, "--no-daemon")
			}
			args = append(args, "--enable", "hooks", "-s", "workspace-write", "-a", "on-request")
			if l.Session != "" {
				args = append(args, resumeCodex, l.Session)
			}
			return append(args, l.Args...)
		},
	})
}
