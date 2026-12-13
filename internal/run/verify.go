package run

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/agents"
	"rkit/internal/core"
	"slices"
	"strings"
	"time"
)

func validateCommands(checks []string) (map[string]bool, error) {
	seen := map[string]bool{}
	for _, check := range checks {
		argv, ok := agents.Words(check)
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
	top := Resolve(strings.TrimSuffix(string(root), "\n"))
	ledger := filepath.Dir(Resolve(dir))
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

func checkSnapshot(r obj) (string, error) {
	cwd := str(r["cwd"])
	current, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(cwd) || cwd != Resolve(current) {
		return "", fmt.Errorf("Run verification and completion from the session directory %q", cwd)
	}
	if os.Getenv("GIT_DIR") != "" || os.Getenv("GIT_WORK_TREE") != "" || os.Getenv("GIT_INDEX_FILE") != "" {
		return "", errors.New("Use the project's default Git worktree and index")
	}
	if object(r["policy"])["mode"] == "enforce" {
		if err := policyIssue(r); err != nil {
			return "", err
		}
	}
	return core.VerificationFingerprint(cwd)
}

func requiredCheck(policy obj, key string) bool {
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
func CheckCounts(r obj) (int, int) {
	total, required := 0, 0
	for _, key := range array(r["checks"]) {
		total++
		if requiredCheck(object(r["policy"]), str(key)) {
			required++
		}
	}
	return required, total - required
}

func checkReport(r, s obj, snapshot string) ([]obj, []string) {
	var rows []obj
	var missing []string
	for _, raw := range array(r["checks"]) {
		key := str(raw)
		last := object(object(s["verification"])[key])
		state := "pending"
		if last != nil {
			state = str(last["state"])
			if state == "passed" && !validComparison(r, s, key, snapshot, last) || last["fingerprint"] != snapshot || number(last["attempt"], -1) != attempt(s) {
				state = "stale"
			}
		}
		required := requiredCheck(object(r["policy"]), key)
		if required && (state != "passed" || number(last["exit_code"], -1) != 0) {
			missing = append(missing, key)
		}
		row := obj{"command": key, "state": state, "last": last, "required": required}
		if k := str(object(r["proofs"])[key]); k != "" {
			row["proof"] = k
			if comparison(k) {
				row["baseline"] = object(s["baselines"])[key]
			}
		}
		rows = append(rows, row)
	}
	return rows, missing
}

func requireChecks(r, s obj) error {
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

func verifySession(args []string, baseline bool) int {
	if len(args) != 1 && (len(args) < 3 || args[1] != "--") {
		fmt.Fprintln(os.Stderr, "Usage: rkit session verify DIR [-- COMMAND ...]")
		return 2
	}
	dir := args[0]
	var argv []string
	if len(args) > 1 {
		argv = args[2:]
	}
	var code int
	var err error
	if baseline {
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

func verify(dir string, argv []string) (int, error) {
	r, err := readRun(dir)
	if err != nil {
		return 1, err
	}
	if len(array(r["checks"])) == 0 {
		return 1, errors.New("No required commands. Declare --check with session new")
	}
	if len(argv) == 0 {
		s, err := status(dir)
		if err != nil {
			return 1, err
		}
		snapshot, err := checkSnapshot(r)
		if err != nil {
			return 1, err
		}
		rows, missing := checkReport(r, s, snapshot)
		report := obj{"goal": r["objective"], "acceptance": r["acceptance_criteria"], "revision": rev(s), "checks": rows, "ready": len(missing) == 0}
		if m := object(r["policy"]); m != nil {
			report["policy"] = m
			if m["mode"] == "observe" {
				if issue := policyIssue(r); issue != nil {
					report["warning"] = clean(issue.Error())
				}
			}
		}
		data, err := core.EncodeJSON(report, true)
		if err != nil {
			return 1, err
		}
		if _, err = os.Stdout.Write(data); err != nil {
			return 1, err
		}
		if len(missing) > 0 {
			return 10, nil
		}
		return 0, nil
	}
	if err := coordinatorOnly(); err != nil {
		return 1, err
	}
	for _, raw := range array(r["checks"]) {
		if words, ok := agents.Words(str(raw)); ok && slices.Equal(words, argv) {
			return runCheck(dir, r, str(raw), argv, false)
		}
	}
	return 1, errors.New("Command does not match a declared check. Run rkit session verify DIR to list checks")
}

// Invalidate earlier success before running. Do not hold the ledger lock
// while a subprocess is active or execute a command loaded from disk.
func runCheck(dir string, r obj, key string, argv []string, resume bool) (int, error) {
	guard, err := checkGuard(dir, key)
	if err != nil {
		return 1, err
	}
	defer guard.Close()
	before, err := checkSnapshot(r)
	if err != nil {
		return 1, err
	}
	s, err := status(dir)
	if err != nil {
		return 1, err
	}
	if resume && currentPass(r, s, key, before) {
		return 0, nil
	}
	kind := str(object(r["proofs"])[key])
	baseline := object(object(s["baselines"])[key])
	if comparison(kind) && (baseline == nil || baseline["fingerprint"] != r["original"] || before == r["original"]) {
		return 1, errors.New("Capture the original baseline and change the worktree before verification")
	}
	pending := obj{"state": "running", "fingerprint": before}
	if comparison(kind) {
		pending["proof"] = kind
		pending["original"] = r["original"]
	}
	previous := object(object(s["verification"])[key])
	if resume && (previous["state"] == "failed" || previous["state"] == "running") {
		pending["retry"] = true
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	if projectCommand(r, key) {
		cmd.Dir = str(object(r["policy"])["root"])
	}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	capture := newOutput()
	if kind == "equivalent" {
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
	after, err := checkSnapshot(r)
	record["exit_code"], record["state"] = code, "failed"
	if err == nil && after != before {
		err = errors.New("Worktree changed during verification. Run the check again")
	}
	if kind == "equivalent" {
		record["sha256"] = capture.sum()
	}
	if err == nil && runErr == nil && kind == "equivalent" && (capture.n == 0 || baseline["sha256"] != capture.sum()) {
		err = errors.New("Output differs from the baseline or is empty")
	}
	if err == nil && runErr == nil {
		record["state"] = "passed"
	}
	if _, saveErr := recordCheck(dir, r, key, record, number(record["started_revision"], -1)); saveErr != nil {
		return 1, saveErr
	}
	if code > 0 {
		return code, nil
	}
	if err != nil {
		return 1, err
	}
	if code < 0 {
		return 1, runErr
	}
	return code, nil
}

func recordCheck(dir string, r obj, key string, record obj, started int64) (obj, error) {
	guard, err := lock(dir)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	s, err := status(dir)
	if err != nil {
		return nil, err
	}
	if Terminal(s["state"]) || r["run_id"] != s["run_id"] {
		return nil, errors.New("Session is closed or has changed")
	}
	results := object(s["verification"])
	if results == nil {
		results = obj{}
		s["verification"] = results
	}
	touch(s)
	if started == 0 {
		rememberProbe(s, key, object(results[key]))
		record["started_revision"], record["attempt"] = rev(s), attempt(s)
	} else if number(object(results[key])["started_revision"], -1) != started || number(record["attempt"], -1) != attempt(s) {
		return nil, ErrRevisionChanged
	}
	record["at"] = s["updated_at"]
	results[key] = record
	if err := save(dir, s); err != nil {
		return nil, err
	}
	return record, event(dir, "session.check", "coordinator", obj{"command": key, "result": record, "revision": rev(s)})
}
