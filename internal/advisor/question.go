package advisor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"rkit/internal/agent"
	"rkit/internal/core"
	"strings"
	"time"
)

type Question struct {
	Kind, Model, Effort, Session string
	Dir, Cwd, Prompt, Message    string
	Timeout                      time.Duration
}

type advisor func(Question) (string, string, error)

var advisors = agent.Bindings[advisor]{}

func newSessionID() (string, error) {
	id, err := core.UUID()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%s-%s-%s-%s", id[:8], id[8:12], id[12:16], id[16:20], id[20:]), nil
}

func Reopen(kind, session string) string {
	p := agent.Lookup(kind)
	if p.Resume == "" {
		return ""
	}
	return p.Program + " " + p.Resume + " " + session
}

func (q Question) Ask() (string, string, error) {
	ask, err := advisors.Require(q.Kind)
	if err != nil {
		return "", "", err
	}
	q.Kind = agent.Lookup(q.Kind).Program
	return ask(q)
}

func (q Question) invoke(argv []string, input string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), q.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, q.Kind, argv...)
	cmd.Dir = q.Cwd
	core.KillTreeOnCancel(cmd)
	cmd.WaitDelay = time.Second
	cmd.Stdin = strings.NewReader(input)
	private := []string{"HERDR_ENV", "RKIT_ADVISOR", "RKIT_RUN_DIR", "RKIT_ROLE", "RKIT_WORKER_ID", "RKIT_ASSIGNMENT_ID", "RKIT_ATTEMPT", "RKIT_LAYOUT", "RKIT_CALLER_SESSION", "RKIT_HOOK_AGENT", "RKIT_PROJECT_DIR"}
	private = append(private, agent.SandboxKeys()...)
	cmd.Env = append(core.EnvWithout(os.Environ(), private...), "HERDR_ENV=0", "RKIT_ADVISOR=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil {
		return out, nil
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("%s: timed out", q.Kind)
	}
	if cmd.ProcessState == nil {
		return nil, fmt.Errorf("%s: %w (check workers.advisor in rkit.local.json)", q.Kind, err)
	}
	reason := strings.TrimSpace(stderr.String())
	if reason == "" {
		reason = strings.TrimSpace(string(out))
	}
	if reason == "" {
		reason = fmt.Sprintf("exit status: %d", cmd.ProcessState.ExitCode())
	}
	words := []rune(reason)
	return out, errors.New(string(words[max(0, len(words)-600):]))
}
