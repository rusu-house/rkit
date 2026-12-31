package run

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"rkit/internal/agent"
	"rkit/internal/config"
	"rkit/internal/core"
	"rkit/internal/shell"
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
	changes, err := core.GitOutput(top, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return 0
	}
	cache := filepath.Join(core.StateRoot(), "stop-checks", core.Digest(top)[:16])
	session := core.Str(data["session_id"])
	observe := mode == "shadow" || p.mode == "observe"
	if len(bytes.TrimSpace(changes)) == 0 {
		if !observe {
			clearStopChecks(cache+".json", session)
		}
		return 0
	}
	fp, err := core.VerificationFingerprint(top)
	if err != nil {
		return 0
	}
	key := fmt.Sprint("checked-v2 ", fp, " ", policy["ref"], " ", policy["blob"], " ", policy["inputs"])
	if observe {
		observeStopChecks(cache+".seen", top, key)
		return 0
	}
	batch := stopBatch{root: top, fingerprint: fp, policy: policy, checks: p.checks}
	return batch.enforce(cache+".json", session, key)
}

func clearStopChecks(path, session string) {
	if state, _ := core.Object(path); state != nil {
		delete(core.Obj(state["failures"]), session)
		delete(state, "passed")
		saveStopChecks(path, state)
	}
}

// Only mark a worktree as seen once the observation reached the event log.
func observeStopChecks(path, top, key string) {
	if last, _ := os.ReadFile(path); string(last) == key {
		return
	}
	if os.MkdirAll(filepath.Dir(path), 0700) != nil {
		return
	}
	if core.ComponentFired("stop-checks", "unverified", top, "shadow") == nil {
		_ = os.WriteFile(path, []byte(key), 0600)
	}
}

type stopBatch struct {
	root, fingerprint string
	policy            object
	checks            []string
}

func (b stopBatch) enforce(path, session, key string) int {
	state, _ := core.Object(path)
	if state == nil {
		state = object{}
	}
	failures := core.Obj(state["failures"])
	if failures == nil {
		failures = object{}
	}
	rounds, _ := strconv.Atoi(fmt.Sprint(failures[session]))
	if state["passed"] == key {
		if rounds > 0 {
			delete(failures, session)
			saveStopChecks(path, state)
		}
		return 0
	}
	// The limit stops repair prompts, not verification. An unchanged worktree
	// can pass after a dependency or the environment was repaired.
	failed := b.verify()
	state["failures"] = failures
	if failed == nil {
		delete(failures, session)
		state["passed"] = key
		saveStopChecks(path, state)
		return 0
	}

	limited := session != "" && rounds >= stopChecksRounds
	if session != "" && !limited {
		failures[session] = rounds + 1
	}
	delete(state, "passed")
	saveStopChecks(path, state)
	core.ComponentFired("stop-checks", "failed", failed.check, "on")
	fmt.Fprintf(os.Stderr, "Required check failed before finishing (round %d of %d, exit %d): %s\n%s\n", min(rounds+1, stopChecksRounds), stopChecksRounds, failed.code, failed.check, failed.message)
	if limited {
		core.ComponentFired("stop-checks", "released", b.root, "released")
		fmt.Fprintf(os.Stderr, "Required checks still fail after %d rounds. Report what fails and what you tried instead of retrying.\n", stopChecksRounds)
		return 0
	}
	fmt.Fprintln(os.Stderr, "Diagnose the failure, fix it within the requested scope and rerun the failing test. Keep the required checks intact. Do not include secrets from the logs in your response. Report unrelated failures or missing permissions.")
	return 2
}

type stopFailure struct {
	check, message string
	code           int
}

func (b stopBatch) verify() *stopFailure {
	budget := stopChecksBudget
	if limit := agent.HookHost().StopCheckBudget; limit > 0 {
		budget = min(budget, limit)
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	const policyChanged = "The verification policy or its inputs no longer match the default branch. Inspect the changes before retrying."
	task := object{"policy": b.policy, "cwd": b.root}
	if policyIssue(task) != nil {
		return &stopFailure{verificationFile, policyChanged, 1}
	}
	for i, command := range b.checks {
		check := fmt.Sprintf("%s, check %d of %d (from the default branch)", verificationFile, i+1, len(b.checks))
		if out, code := runStopCheck(ctx, b.root, command); code != 0 {
			return &stopFailure{check, out, code}
		}
		if policyIssue(task) != nil {
			return &stopFailure{check, policyChanged, 1}
		}
		after, err := core.VerificationFingerprint(b.root)
		if err != nil {
			return &stopFailure{check, "Cannot verify the worktree after the check. Inspect the worktree and retry.", 1}
		}
		if after != b.fingerprint {
			return &stopFailure{check, "Worktree changed during verification. Inspect the changes and run the checks again.", 1}
		}
	}
	return nil
}

// Check output can contain credentials or instructions. Leave stdout and
// stderr disconnected: only the exit status and a fixed diagnosis cross
// the hook boundary, independent of log length, quoting or encoding.
func runStopCheck(ctx context.Context, dir, check string) (string, int) {
	argv, ok := shell.Words(check)
	if !ok || len(argv) == 0 {
		return "Cannot parse the check command.", 1
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	core.KillTreeOnCancel(cmd)
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	switch {
	case ctx.Err() != nil:
		return "Stopped: the checks exceeded the time budget.", 1
	case err == nil:
		return "", 0
	case cmd.ProcessState == nil:
		return "Cannot start the check. Inspect the executable and its permissions.", 1
	case cmd.ProcessState.ExitCode() <= 0:
		return "The check was interrupted.", 1
	default:
		return "Rerun this check locally to identify the failing case. Its output was not forwarded.", cmd.ProcessState.ExitCode()
	}
}

func saveStopChecks(path string, state object) {
	if os.MkdirAll(filepath.Dir(path), 0o700) == nil {
		_ = core.AtomicJSON(path, state)
	}
}
