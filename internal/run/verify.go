package run

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"rkit/internal/core"
	"rkit/internal/shell"
)

func validateCommands(checks []string) (map[string]bool, error) {
	seen := map[string]bool{}
	for _, check := range checks {
		argv, ok := shell.Words(check)
		if !ok || len(argv) == 0 || argv[0] == "" || strings.ContainsAny(check, "\x00\r\n") || clean(check) != check {
			return nil, errors.New("Specify a single command per --check without credentials or line breaks")
		}
		key := strings.Join(argv, "\x00")
		if seen[key] {
			return nil, errors.New("Duplicate --check command")
		}
		seen[key] = true
	}
	return seen, nil
}

func validateChecks(checks []string, cwd, dir string) error {
	if _, err := validateCommands(checks); err != nil {
		return err
	}
	root, err := core.GitOutput(cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("Checks require a Git worktree: %w", err)
	}
	// The session and its parent lock must not invalidate their own evidence.
	top := core.RealPath(strings.TrimSuffix(string(root), "\n"))
	ledger := filepath.Dir(core.RealPath(dir))
	if rel, e := filepath.Rel(top, ledger); e == nil && filepath.IsLocal(rel) {
		for _, path := range []string{filepath.Join(rel, ".state.lock"), filepath.Join(rel, filepath.Base(dir)) + "/"} {
			if _, err := core.GitOutput(top, "check-ignore", "-q", "--", path); err != nil {
				return errors.New("Keep session records outside the worktree or in a Git-ignored directory")
			}
		}
	}
	_, err = core.GitOutput(cwd, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return fmt.Errorf("Checks require a Git worktree with a commit: %w", err)
	}
	return nil
}

func checkSnapshot(r object) (string, error) {
	cwd := core.Str(r["cwd"])
	current, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(cwd) || cwd != core.RealPath(current) {
		return "", fmt.Errorf("Run verification and completion from the original project directory %q", cwd)
	}
	if err := checkGitEnvironment(); err != nil {
		return "", err
	}
	if core.Obj(r["policy"])["mode"] == "enforce" {
		if err := policyIssue(r); err != nil {
			return "", err
		}
	}
	return core.VerificationFingerprint(cwd)
}

func requiredCheck(policy object, key string) bool {
	if policy["mode"] != "observe" {
		return true
	}
	switch v := policy["observe"].(type) {
	case []string:
		return !slices.Contains(v, key)
	case []any:
		return !slices.Contains(v, any(key))
	}
	return true
}

// CheckCounts reports mandatory and advisory commands separately.
func CheckCounts(r object) (int, int) {
	total, required := 0, 0
	for _, key := range core.Array(r["checks"]) {
		total++
		if requiredCheck(core.Obj(r["policy"]), core.Str(key)) {
			required++
		}
	}
	return required, total - required
}

type checkResult struct {
	last  object
	state string
}

// A report, a continuation and the session metrics must agree about which
// results still apply to this attempt and worktree.
func inspectCheck(r, s object, key, snapshot string) checkResult {
	last := core.Obj(core.Obj(s["verification"])[key])
	if last == nil {
		return checkResult{state: "pending"}
	}
	state := core.Str(last["state"])
	if last["fingerprint"] != snapshot || core.Int(last["attempt"], -1) != attempt(s) || state == "passed" && !validComparison(r, s, key, snapshot, last) {
		state = "stale"
	}
	return checkResult{last: last, state: state}
}

func (c checkResult) passed() bool {
	return c.state == "passed" && core.Int(c.last["exit_code"], -1) == 0
}

func checkReport(r, s object, snapshot string) ([]object, []string) {
	var rows []object
	var missing []string
	for _, raw := range core.Array(r["checks"]) {
		key := core.Str(raw)
		result := inspectCheck(r, s, key, snapshot)
		required := requiredCheck(core.Obj(r["policy"]), key)
		if required && !result.passed() {
			missing = append(missing, key)
		}
		row := object{"command": key, "state": result.state, "last": result.last, "required": required}
		if k := core.Str(core.Obj(r["proofs"])[key]); k != "" {
			row["proof"] = k
			if comparison(k) {
				row["baseline"] = core.Obj(s["baselines"])[key]
			}
		}
		rows = append(rows, row)
	}
	return rows, missing
}

func requireChecks(r, s object) error {
	if os.Getenv("RKIT_RUN_DIR") != "" {
		return errors.New("Only the coordinator can accept checks")
	}
	snapshot, err := checkSnapshot(r)
	if data := observation(r, s, snapshot, err); data != nil {
		s["observation"] = data
		if n, opt := CheckCounts(r); n == 0 && opt > 0 {
			return nil
		}
	}
	if err != nil {
		return err
	}
	rows, missing := checkReport(r, s, snapshot)
	if len(rows) == 0 {
		return errors.New("Missing check definitions")
	}
	if len(missing) > 0 {
		return fmt.Errorf("Required checks not passed on this worktree: %s. Run rkit session verify DIR -- COMMAND", strings.Join(missing, ", "))
	}
	s["verified_snapshot"] = snapshot
	return nil
}

func verifySession(action string, args []string) int {
	spec, _ := Session.Child(action)
	dir, argv, err := parseCommand(args, spec)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	var code int
	if action == "baseline" {
		code, err = baselineCheck(dir, argv)
	} else {
		code, err = verify(dir, argv)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, clean(err.Error()))
		return 1
	}
	return code
}

// currentChecks returns the shared verdict and the per-command details.
// A revision alone cannot tell whether the worktree still matches a pass.
func currentChecks(dir string, r object) (object, []object, error) {
	s, err := Status(dir)
	if err != nil {
		return nil, nil, err
	}
	id, ok := r["run_id"].(string)
	if !ok || s["run_id"] != id || core.Int(s["revision"], -1) < 0 {
		return nil, nil, errors.New("Invalid or mismatched session records")
	}
	snapshot, err := checkSnapshot(r)
	if err != nil {
		return nil, nil, err
	}
	rows, missing := checkReport(r, s, snapshot)
	report := object{"revision": rev(s), "ready": len(missing) == 0}
	if core.Obj(r["policy"])["mode"] == "observe" {
		if issue := policyIssue(r); issue != nil {
			report["warning"] = clean(issue.Error())
		}
	}
	// A check can start or finish while the worktree is being read.
	latest, err := Status(dir)
	if err != nil {
		return nil, nil, err
	}
	if latest["run_id"] != id || core.Int(latest["revision"], -1) != rev(s) {
		return nil, nil, ErrRevisionChanged
	}
	return report, rows, nil
}

func verify(dir string, argv []string) (int, error) {
	r, err := Spec(dir)
	if err != nil {
		return 1, err
	}
	if len(core.Array(r["checks"])) == 0 {
		return 1, errors.New("No required commands. Declare --check with session new")
	}
	if len(argv) == 0 {
		report, rows, err := currentChecks(dir, r)
		if err != nil {
			return 1, err
		}
		report["goal"], report["acceptance"], report["checks"] = r["objective"], r["acceptance_criteria"], rows
		if m := core.Obj(r["policy"]); m != nil {
			report["policy"] = m
		}
		data, err := core.EncodeJSON(report, true)
		if err != nil {
			return 1, err
		}
		if _, err = os.Stdout.Write(data); err != nil {
			return 1, err
		}
		if report["ready"] != true {
			return 10, nil
		}
		return 0, nil
	}
	if err := coordinatorOnly(); err != nil {
		return 1, err
	}
	for _, raw := range core.Array(r["checks"]) {
		if words, ok := shell.Words(core.Str(raw)); ok && slices.Equal(words, argv) {
			return runCheck(dir, r, core.Str(raw), argv, nil)
		}
	}
	return 1, errors.New("Command does not match a declared check. Run rkit session verify DIR to list checks")
}

// A batch can compare consecutive passes against one snapshot. Never use
// this shortcut to run a command or accept the batch's final result.
type checkBatch struct {
	snapshot string
	skipped  int
}

// Project checks run at the project root. Other checks inherit the caller's
// working directory, which checkSnapshot has already validated.
func checkProcess(r object, key string, argv []string) *exec.Cmd {
	cmd := exec.Command(argv[0], argv[1:]...)
	if projectCommand(r, key) {
		cmd.Dir = core.Str(core.Obj(r["policy"])["root"])
	}
	return cmd
}

// Invalidate earlier success before running. Do not hold the ledger lock
// while a subprocess is active or execute a command loaded from disk.
func runCheck(dir string, r object, key string, argv []string, batch *checkBatch) (int, error) {
	guard, err := checkGuard(dir, key)
	if err != nil {
		return 1, err
	}
	defer guard.Close()
	s, err := Status(dir)
	if err != nil {
		return 1, err
	}
	if batch != nil && batch.snapshot != "" && inspectCheck(r, s, key, batch.snapshot).passed() {
		batch.skipped++
		return 0, nil
	}
	before, err := checkSnapshot(r)
	if err != nil {
		return 1, err
	}
	if batch != nil && inspectCheck(r, s, key, before).passed() {
		batch.snapshot = before
		batch.skipped++
		return 0, nil
	}
	pending, err := pendingCheck(r, s, key, before, batch != nil)
	if err != nil {
		return 1, err
	}
	cmd := checkProcess(r, key, argv)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	capture := newOutput()
	equivalent := pending["proof"] == "equivalent"
	if equivalent {
		cmd.Stdout = capture
	}
	pending["program"] = programID(cmd)
	record, err := recordCheck(dir, r, key, pending, 0)
	if err != nil {
		return 1, err
	}
	start := time.Now()
	runErr := cmd.Run()
	record["launched"] = cmd.ProcessState != nil
	record["duration_ms"] = time.Since(start).Milliseconds()
	code := cmd.ProcessState.ExitCode()
	record["exit_code"], record["state"] = code, "failed"
	if equivalent {
		record["sha256"] = capture.sum()
	}
	after, err := checkSnapshot(r)
	baseline := core.Obj(core.Obj(s["baselines"])[key])
	switch {
	case err != nil:
	case after != before:
		err = errors.New("Worktree changed during verification. Run the check again")
	case runErr != nil:
	case equivalent && (capture.n == 0 || baseline["sha256"] != record["sha256"]):
		err = errors.New("Output differs from the baseline or is empty")
	default:
		record["state"] = "passed"
		if batch != nil {
			batch.snapshot = after
		}
	}
	if _, saveErr := recordCheck(dir, r, key, record, core.Int(record["started_revision"], -1)); saveErr != nil {
		return 1, saveErr
	}
	switch {
	case code > 0:
		return code, nil
	case err != nil:
		return 1, err
	case code < 0:
		return 1, runErr
	}
	return code, nil
}

func pendingCheck(r, s object, key, snapshot string, resume bool) (object, error) {
	pending := object{"state": "running", "fingerprint": snapshot}
	if kind := core.Str(core.Obj(r["proofs"])[key]); comparison(kind) {
		baseline := core.Obj(core.Obj(s["baselines"])[key])
		if baseline == nil || baseline["fingerprint"] != r["original"] || snapshot == r["original"] {
			return nil, errors.New("Capture the original baseline and change the worktree before verification")
		}
		pending["proof"], pending["original"] = kind, r["original"]
	}
	previous := core.Obj(core.Obj(s["verification"])[key])
	if resume && (previous["state"] == "failed" || previous["state"] == "running") {
		pending["retry"] = true
	}
	return pending, nil
}

func recordCheck(dir string, r object, key string, record object, started int64) (object, error) {
	s, guard, err := LockStatus(dir)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	if Terminal(s["state"]) || r["run_id"] != s["run_id"] {
		return nil, errors.New("Session is closed or has changed")
	}
	results := core.Obj(s["verification"])
	if results == nil {
		results = object{}
		s["verification"] = results
	}
	touch(s)
	if started == 0 {
		rememberProbe(s, key, core.Obj(results[key]))
		record["started_revision"], record["attempt"] = rev(s), attempt(s)
	} else if core.Int(core.Obj(results[key])["started_revision"], -1) != started || core.Int(record["attempt"], -1) != attempt(s) {
		return nil, ErrRevisionChanged
	}
	record["at"] = s["updated_at"]
	results[key] = record
	if err := save(dir, s); err != nil {
		return nil, err
	}
	return record, event(dir, "session.check", "coordinator", object{"command": key, "result": record, "revision": rev(s)})
}
