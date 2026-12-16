package run

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/config"
	"rkit/internal/core"
	"rkit/internal/shell"
	"slices"
	"strconv"
	"strings"
	"time"
)

const stopChecksRounds = 3

var stopChecksBudget = 25 * time.Minute

func stopChecks(data object) int {
	mode := config.StopChecks.Mode()
	if mode == "off" {
		return 0
	}
	cwd := core.Str(data["cwd"])
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	policy, p, err := projectPolicy(cwd)
	if err != nil || policy == nil || len(p.checks) == 0 {
		return 0
	}
	top := core.Str(policy["root"])
	changes, err := core.GitOutput(top, "status", "--porcelain")
	if err != nil || len(bytes.TrimSpace(changes)) == 0 {
		return 0
	}
	fp, err := core.VerificationFingerprint(top)
	if err != nil {
		return 0
	}
	dir, name := filepath.Join(core.StateRoot(), "stop-checks"), core.Digest(top)[:16]
	key := fmt.Sprint(fp, " ", policy["ref"], " ", policy["blob"], " ", policy["inputs"])
	if mode == "shadow" || p.mode == "observe" {
		seen := filepath.Join(dir, name+".seen")
		if last, _ := os.ReadFile(seen); string(last) != key && os.MkdirAll(dir, 0o700) == nil && core.ComponentFired("stop-checks", "unverified", top, "shadow") == nil {
			_ = os.WriteFile(seen, []byte(key), 0o600)
		}
		return 0
	}
	path := filepath.Join(dir, name+".json")
	state, _ := core.Object(path)
	if state == nil {
		state = object{}
	}
	if state["passed"] == key {
		return 0
	}
	session := core.Str(data["session_id"])
	failures := core.Obj(state["failures"])
	if failures == nil {
		failures = object{}
	}
	rounds, _ := strconv.Atoi(fmt.Sprint(failures[session]))
	if session != "" && rounds >= stopChecksRounds {
		core.ComponentFired("stop-checks", "released", top, "released")
		fmt.Fprintf(os.Stderr, "Required checks still fail after %d rounds. Report what fails and what you tried instead of retrying.\n", stopChecksRounds)
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), stopChecksBudget)
	defer cancel()
	for _, check := range append(slices.Clone(p.checks), "") {
		out, code := guardedStopCheck(ctx, policy, top, check)
		if code == 0 {
			continue
		}
		if session != "" {
			failures[session] = rounds + 1
		}
		state["failures"] = failures
		saveStopChecks(path, state)
		core.ComponentFired("stop-checks", "failed", check, "on")
		fmt.Fprintf(os.Stderr, "Required check failed before finishing (round %d of %d): %s\n%s\n", rounds+1, stopChecksRounds, check, out)
		fmt.Fprintln(os.Stderr, "Fix the cause and finish again. If the failure is unrelated to this change, say so in your report.")
		return 2
	}
	delete(failures, session)
	state["failures"] = failures
	state["passed"] = key
	saveStopChecks(path, state)
	return 0
}

func guardedStopCheck(ctx context.Context, policy object, top, check string) (string, int) {
	if issue := policyIssue(object{"policy": policy, "cwd": top}); issue != nil {
		return issue.Error(), 1
	}
	if check == "" {
		return "", 0
	}
	return runStopCheck(ctx, top, check)
}

func runStopCheck(ctx context.Context, dir, check string) (string, int) {
	argv, ok := shell.Words(check)
	if !ok || len(argv) == 0 {
		return "Cannot parse the check command.", 1
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	core.KillTreeOnCancel(cmd)
	cmd.WaitDelay = 5 * time.Second
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	code := 0
	if err != nil {
		code = 1
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() > 0 {
			code = cmd.ProcessState.ExitCode()
		}
	}
	if ctx.Err() != nil {
		buf.WriteString("\nStopped: the checks exceeded the time budget.")
	}
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	if len(lines) > 60 {
		lines = lines[len(lines)-60:]
	}
	return strings.Join(lines, "\n"), code
}

func saveStopChecks(path string, state object) {
	if os.MkdirAll(filepath.Dir(path), 0o700) == nil {
		_ = core.AtomicJSON(path, state)
	}
}
