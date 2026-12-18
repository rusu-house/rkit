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

// Exec uses the same generated role permissions as an interactive worker.
// Only the final message crosses the process boundary into the session log.
func Exec(ctx context.Context, route object, dir, repo string, w object, prompt, ledger string) (string, error) {
	// Redact only the decoded report, never intermediate file requests.
	report, err := execute(ctx, route, dir, repo, w, prompt, ledger)
	if err != nil {
		return "", err
	}
	report = core.Sanitize(report, -1)
	if strings.TrimSpace(report) == "" {
		return "", errors.New("Empty worker report")
	}
	return report, nil
}

func execute(ctx context.Context, route object, dir, repo string, w object, prompt, ledger string) (string, error) {
	kind := core.Str(route["kind"])
	host, err := workers.Require(kind)
	if err != nil || (host.batch == nil && host.native == nil) || host.report == nil || core.Truth(route["settings"]) || core.Truth(route[agent.Lookup(kind).ChannelKey]) {
		return "", errors.New("Unsupported native worker settings")
	}
	if host.native != nil {
		return host.native(route, dir, core.Str(w["cwd"]), prompt, func(argv []string, input string) (string, error) {
			return invokeBatch(ctx, route, host, dir, argv, input, ledger)
		})
	}
	a, err := WorkerArgs(route, dir, repo, w)
	if err != nil {
		return "", err
	}
	return invokeBatch(ctx, route, host, core.Str(w["cwd"]), host.batch(a), prompt, ledger)
}

func invokeBatch(ctx context.Context, route object, host workerAdapter, cwd string, argv []string, prompt, ledger string) (string, error) {
	kind := core.Str(route["kind"])
	cmd := exec.CommandContext(ctx, agent.Lookup(kind).Program, argv...)
	cmd.Dir = cwd
	var err error
	cmd.Env, err = execEnv(cmd.Environ(), kind, core.Str(route["role"]))
	if err != nil {
		return "", err
	}
	cmd.Stdin = strings.NewReader(prompt)
	var out, diagnostic boundedOutput
	cmd.Stdout, cmd.Stderr = &out, &diagnostic
	core.KillTreeOnCancel(cmd)
	cmd.WaitDelay = 2 * time.Second
	started := time.Now()
	err = cmd.Run()
	// Usage is observational only. Never write raw model output to the ledger.
	usage := parseUsage(kind, out.buf.Bytes(), out.overflow || err != nil)
	usage["duration_ms"] = time.Since(started).Milliseconds()
	usage["kind"] = kind
	_ = core.AppendEvent(ledger, "native.usage", "runtime", usage, 0600)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return finalMessage(host.report, out, diagnostic, err)
}

func execEnv(inherited []string, kind, role string) ([]string, error) {
	extra, err := PaneEnv(kind, true)
	if err != nil {
		return nil, err
	}
	removed := append(agent.SessionKeys(), "RKIT_LAUNCH_TERMINAL", "RKIT_RUN_DIR", "RKIT_ASSIGNMENT_ID", "RKIT_WORKER_ID")
	var env []string
	for _, pair := range inherited {
		key, _, _ := strings.Cut(pair, "=")
		if !strings.HasPrefix(key, "HERDR_") && !strings.HasPrefix(key, "GIT_") && !slices.Contains(removed, key) {
			env = append(env, pair)
		}
	}
	for key, value := range extra {
		env = append(env, key+"="+value)
	}
	return append(env, "RKIT_ROLE="+role), nil
}

func finalMessage(report func([]byte) string, out, diagnostic boundedOutput, runErr error) (string, error) {
	data := out.buf.Bytes()
	if out.overflow || !utf8.Valid(data) {
		return "", errors.New("Invalid or oversized agent output")
	}
	result := ""
	if runErr == nil {
		result = strings.TrimSpace(report(data))
	}
	if result == "" {
		if diagnostic.overflow {
			return "", errors.New("Oversized agent diagnostic")
		}
		if err := providerFailure(data, diagnostic.buf.Bytes()); err != nil {
			return "", err
		}
	}
	if runErr != nil {
		var exit *exec.ExitError
		if errors.Is(runErr, syscall.EAGAIN) || (errors.As(runErr, &exit) && exit.ExitCode() == 75) {
			return "", ErrTemporary
		}
		return "", errors.New("Agent CLI failed. Check installation, authentication and role settings")
	}
	if result == "" || len(result) > 128<<10 {
		return "", errors.New("Missing, failed or oversized final message")
	}
	return result, nil
}
