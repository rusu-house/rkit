package dispatch

import (
	"ai-harness/internal/adapter"
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

func init() {
	hosts.Register(adapter.Codex, host{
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
	cwd, err := absolute(target)
	if err != nil {
		return err
	}
	if cwd != dir {
		return errors.New("Set the Codex CI manager's cwd to the session directory")
	}
	repo, err = absolute(repo)
	if err != nil {
		return err
	}
	if within(repo, dir) {
		return errors.New("Keep the Codex CI manager's session directory outside the repository")
	}
	return nil
}

func monitorPrompt(_ string, native bool, ci *strings.Replacer) (string, error) {
	note, err := instructions("ci-manager.md")
	if err != nil {
		return "", err
	}
	body := "\n\n" + strings.NewReplacer("PR watcher (`pr_watch.py`)", "PR watcher", "PR watcher (`ai-harness pr-watch`)", "PR watcher", "PR watcher (`rkit pr-watch`)", "PR watcher").Replace(ci.Replace(note))
	if !native {
		body += "\nUse the exact PR URL in run.json trigger.pr_url. Keep running unified-exec sessions in the foreground and poll write_stdin until the watcher exits."
	}
	body += "\nFor every gh run view/list command append --repo OWNER/REPO, deriving OWNER/REPO from the saved PR URL. Do not rely on cwd or inherited GH_REPO."
	return body, nil
}
