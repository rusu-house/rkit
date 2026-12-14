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
	"strconv"
	"strings"
	"time"
)

const stopVerifyRounds = 3

var stopVerifyTimeout = 20 * time.Minute

func stopVerify(data obj) int {
	mode := config.StopVerify.Mode()
	if mode == "off" {
		return 0
	}
	cwd := str(data["cwd"])
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	policy, p, err := projectPolicy(cwd)
	if err != nil || policy == nil || len(p.checks) == 0 {
		return 0
	}
	top := str(policy["root"])
	changes, err := core.GitOutput(top, "status", "--porcelain")
	if err != nil || len(bytes.TrimSpace(changes)) == 0 {
		return 0
	}
	fp, err := core.VerificationFingerprint(top)
	if err != nil {
		return 0
	}
	path := filepath.Join(core.StateRoot(), "stop-verify", digest(top)[:16]+".json")
	state, _ := core.Object(path)
	if state == nil {
		state = obj{}
	}
	if state["passed"] == fp {
		return 0
	}
	if mode == "shadow" {
		fired("stop-verify", "unverified", top, "shadow")
		return 0
	}
	session := str(data["session_id"])
	failures := object(state["failures"])
	if failures == nil {
		failures = obj{}
	}
	rounds, _ := strconv.Atoi(fmt.Sprint(failures[session]))
	if session != "" && rounds >= stopVerifyRounds {
		fired("stop-verify", "released", top, "released")
		fmt.Fprintf(os.Stderr, "Required checks still fail after %d rounds. Report what fails and what you tried instead of retrying.\n", stopVerifyRounds)
		return 0
	}
	for _, check := range p.checks {
		out, code := runStopCheck(top, check)
		if code == 0 {
			continue
		}
		if session != "" {
			failures[session] = rounds + 1
		}
		state["failures"] = failures
		saveStopVerify(path, state)
		fired("stop-verify", "failed", check, "on")
		fmt.Fprintf(os.Stderr, "Required check failed before finishing (round %d of %d): %s\n%s\n", rounds+1, stopVerifyRounds, check, out)
		fmt.Fprintln(os.Stderr, "Fix the cause and finish again. If the failure is unrelated to this change, say so in your report.")
		return 2
	}
	delete(failures, session)
	state["failures"] = failures
	state["passed"] = fp
	saveStopVerify(path, state)
	return 0
}

func runStopCheck(dir, check string) (string, int) {
	ctx, cancel := context.WithTimeout(context.Background(), stopVerifyTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", check)
	cmd.Dir = dir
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
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	if len(lines) > 60 {
		lines = lines[len(lines)-60:]
	}
	return strings.Join(lines, "\n"), code
}

func saveStopVerify(path string, state obj) {
	if os.MkdirAll(filepath.Dir(path), 0o700) == nil {
		_ = core.AtomicJSON(path, state)
	}
}
