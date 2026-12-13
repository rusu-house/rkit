package agents

import (
	"ai-harness/internal/adapter"
	"ai-harness/internal/core"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

type boundedOutput struct {
	buf      bytes.Buffer
	overflow bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > 8<<20 {
		b.overflow = true
		return len(p), nil
	}
	return b.buf.Write(p)
}

// RunNative uses the same generated role permissions as an interactive worker.
// Only the final message crosses the process boundary into the session log.
func RunNative(ctx context.Context, route object, dir, repo string, w object, prompt string) (string, error) {
	kind := str(route["kind"])
	host, err := workers.Require(kind)
	if err != nil || host.batch == nil || host.report == nil || truth(route["settings"]) || truth(route[adapter.Lookup(kind).ChannelKey]) {
		return "", errors.New("Unsupported native worker settings")
	}
	a, err := WorkerArgs(route, dir, repo, w)
	if err != nil {
		return "", err
	}
	env, err := PaneEnv(kind, true)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, adapter.Lookup(kind).Program, host.batch(a)...)
	cmd.Dir = str(w["cwd"])
	sessions := adapter.SessionKeys()
	for _, pair := range cmd.Environ() {
		key, _, _ := strings.Cut(pair, "=")
		if strings.HasPrefix(key, "HERDR_") || strings.HasPrefix(key, "GIT_") || slices.Contains(sessions, key) || key == "AI_HARNESS_LAUNCH_TERMINAL" || key == "AI_HARNESS_RUN_DIR" || key == "AI_HARNESS_ASSIGNMENT_ID" || key == "AI_HARNESS_WORKER_ID" {
			continue
		}
		cmd.Env = append(cmd.Env, pair)
	}
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	cmd.Env = append(cmd.Env, "AI_HARNESS_ROLE="+str(route["role"]))
	cmd.Stdin = strings.NewReader(prompt)
	var out boundedOutput
	cmd.Stdout = &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", errors.New("Agent CLI failed. Check installation, authentication and role settings")
	}
	if out.overflow || !utf8.Valid(out.buf.Bytes()) {
		return "", errors.New("Invalid or oversized agent output")
	}
	result := strings.TrimSpace(host.report(out.buf.Bytes()))
	if result == "" || len(result) > 128<<10 {
		return "", errors.New("Missing, failed or oversized final message")
	}
	return core.Sanitize(result, len(result)), nil
}
