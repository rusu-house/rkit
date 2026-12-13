// Package provider translates agent requests to product-specific commands.
package provider

import (
	"ai-harness/internal/adapter"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

type Question struct {
	Kind, Model, Effort, Session string
	Dir, Cwd, Prompt, Message    string
	Timeout                      time.Duration
}

type advisor func(Question) (string, string, error)

var advisors = adapter.Bindings[advisor]{}

func Reopen(kind, session string) string {
	p := adapter.Lookup(kind)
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
	q.Kind = adapter.Lookup(q.Kind).Program
	return ask(q)
}

func (q Question) invoke(argv []string, input string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), q.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, q.Kind, argv...)
	cmd.Dir = q.Cwd
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	cmd.Stdin = strings.NewReader(input)
	cmd.Env = []string{"HERDR_ENV=0", "AI_HARNESS_ADVISOR=1"}
	sandbox := adapter.SandboxKeys()
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if slices.Contains(sandbox, key) {
			continue
		}
		switch key {
		case "HERDR_ENV", "AI_HARNESS_ADVISOR", "AI_HARNESS_RUN_DIR", "AI_HARNESS_ROLE", "AI_HARNESS_WORKER_ID", "AI_HARNESS_ASSIGNMENT_ID", "AI_HARNESS_ATTEMPT", "AI_HARNESS_LAYOUT", "AI_HARNESS_CALLER_SESSION", "AI_HARNESS_HOOK_AGENT", "AI_HARNESS_PROJECT_DIR":
			continue
		}
		cmd.Env = append(cmd.Env, kv)
	}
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
		reason := err.Error()
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			reason = "No such file or directory (os error 2)"
		}
		return nil, fmt.Errorf("%s: %s (check workers.advisor in harness.local.json)", q.Kind, reason)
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
