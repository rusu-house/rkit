package worker

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"rkit/internal/agent"
	"rkit/internal/core"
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

// ErrTemporary covers transient launches, EX_TEMPFAIL and explicit service outages.
var ErrTemporary = errors.New("Temporary agent CLI failure")

// RunNative uses the same generated role permissions as an interactive worker.
// Only the final message crosses the process boundary into the session log.
func RunNative(ctx context.Context, route object, dir, repo string, w object, prompt string) (string, error) {
	return RunMetered(ctx, route, dir, repo, w, prompt, dir)
}

func RunMetered(ctx context.Context, route object, dir, repo string, w object, prompt, ledger string) (string, error) {
	kind := core.Str(route["kind"])
	host, err := workers.Require(kind)
	if err != nil || host.batch == nil || host.report == nil || core.Truth(route["settings"]) || core.Truth(route[agent.Lookup(kind).ChannelKey]) {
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
	cmd := exec.CommandContext(ctx, agent.Lookup(kind).Program, host.batch(a)...)
	cmd.Dir = core.Str(w["cwd"])
	sessions := agent.SessionKeys()
	for _, pair := range cmd.Environ() {
		key, _, _ := strings.Cut(pair, "=")
		if strings.HasPrefix(key, "HERDR_") || strings.HasPrefix(key, "GIT_") || slices.Contains(sessions, key) || key == "RKIT_LAUNCH_TERMINAL" || key == "RKIT_RUN_DIR" || key == "RKIT_ASSIGNMENT_ID" || key == "RKIT_WORKER_ID" {
			continue
		}
		cmd.Env = append(cmd.Env, pair)
	}
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	cmd.Env = append(cmd.Env, "RKIT_ROLE="+core.Str(route["role"]))
	cmd.Stdin = strings.NewReader(prompt)
	var out, diagnostic boundedOutput
	cmd.Stdout, cmd.Stderr = &out, &diagnostic
	core.KillTreeOnCancel(cmd)
	cmd.WaitDelay = 2 * time.Second
	started := time.Now()
	err = cmd.Run()
	// Usage is observational only. Never write raw model output to the ledger.
	usage := nativeUsage(kind, out.buf.Bytes(), out.overflow || err != nil)
	usage["duration_ms"] = time.Since(started).Milliseconds()
	usage["kind"] = kind
	_ = core.AppendEvent(ledger, "native.usage", "runtime", usage, 0600)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if out.overflow || !utf8.Valid(out.buf.Bytes()) {
		return "", errors.New("Invalid or oversized agent output")
	}
	result := ""
	if err == nil {
		result = strings.TrimSpace(host.report(out.buf.Bytes()))
	}
	if result == "" {
		if diagnostic.overflow {
			return "", errors.New("Oversized agent diagnostic")
		}
		if classified := providerFailure(out.buf.Bytes(), diagnostic.buf.Bytes()); classified != nil {
			return "", classified
		}
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.Is(err, syscall.EAGAIN) || (errors.As(err, &exit) && exit.ExitCode() == 75) {
			return "", ErrTemporary
		}
		return "", errors.New("Agent CLI failed. Check installation, authentication and role settings")
	}
	if result == "" || len(result) > 128<<10 {
		return "", errors.New("Missing, failed or oversized final message")
	}
	return core.Sanitize(result, -1), nil
}
