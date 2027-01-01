package dispatch

import (
	"context"
	"errors"
	"os/exec"
	"rkit/internal/agent"
	"rkit/internal/core"
	"time"
)

func init() {
	hosts.Register(agent.Codex, host{
		validateCI:     validateRunDir,
		ciPrompt:       monitorPrompt,
		workingReceipt: true,
		startup:        answerStartup,
		notify: func(_, _, session, prompt string) object {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := command(ctx, exec.CommandContext(ctx, "codex", "queue", "--thread", session, "--message", prompt)); err != nil {
				return pending("Cannot confirm wake-up in the Codex session queue")
			}
			return object{"state": "queued"}
		},
	})
}

func validateRunDir(dir, repo, target string, worktree bool) error {
	if worktree {
		return errors.New("Codex CI manager does not accept a worktree")
	}
	cwd, err := core.Absolute(target)
	if err != nil {
		return err
	}
	if cwd != dir {
		return errors.New("Set the Codex CI manager's cwd to the work record directory")
	}
	repo, err = core.Absolute(repo)
	if err != nil {
		return err
	}
	if core.Within(repo, dir) {
		return errors.New("Keep the Codex CI manager's work record directory outside the repository")
	}
	return nil
}

func monitorPrompt() (string, error) {
	note, err := instructions("ci-manager.md")
	if err != nil {
		return "", err
	}
	return "\n\n" + note + "\ngh run view と gh run list のコマンドには、必ず --repo OWNER/REPO を付ける。OWNER/REPO は保存された PR の URL から求める。cwd や引き継いだ GH_REPO には頼らない。", nil
}
