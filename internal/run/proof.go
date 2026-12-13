package run

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/agents"
	"rkit/internal/core"
	"slices"
)

var proofKinds = []string{"prove", "regression", "equivalent"}

func comparison(k string) bool { return k == "regression" || k == "equivalent" }

func declareProofs(r obj, o options) error {
	proofs := obj{}
	for _, k := range proofKinds {
		for _, cmd := range o["--"+k] {
			proofs[cmd] = k
			if comparison(k) && r["original"] == nil {
				snapshot, err := checkSnapshot(r)
				if err != nil {
					return err
				}
				r["original"] = snapshot
			}
		}
	}
	if len(proofs) > 0 {
		r["proofs"] = proofs
	}
	return nil
}

// Compare streams without retaining the program's output in memory or on disk.
type outputHash struct {
	h hash.Hash
	n int64
}

func newOutput() *outputHash                      { return &outputHash{h: sha256.New()} }
func (b *outputHash) Write(p []byte) (int, error) { b.n += int64(len(p)); return b.h.Write(p) }
func (b *outputHash) sum() string                 { return fmt.Sprintf("%x", b.h.Sum(nil)) }

func checkGuard(dir, key string) (*os.File, error) {
	return core.Lock(filepath.Join(dir, ".verify-"+digest(key)+".lock"), false)
}

func coordinatorOnly() error {
	if os.Getenv("RKIT_RUN_DIR") != "" || os.Getenv("RKIT_ROLE") != "" {
		return errors.New("Only the coordinator can verify work")
	}
	return nil
}

func baselineCheck(dir string, argv []string) (int, error) {
	if err := coordinatorOnly(); err != nil {
		return 1, err
	}
	r, err := readRun(dir)
	if err != nil {
		return 1, err
	}
	for key, v := range object(r["proofs"]) {
		words, ok := agents.Words(key)
		if ok && comparison(str(v)) && slices.Equal(words, argv) {
			return captureBaseline(dir, r, key, str(v), argv)
		}
	}
	return 1, errors.New("Specify a declared comparison: session baseline DIR -- COMMAND ...")
}

func captureBaseline(dir string, r obj, key, kind string, argv []string) (int, error) {
	guard, err := checkGuard(dir, key)
	if err != nil {
		return 1, err
	}
	defer guard.Close()
	before, err := checkSnapshot(r)
	if err != nil {
		return 1, err
	}
	if before != r["original"] {
		return 1, errors.New("Baseline requires the original worktree")
	}
	s, err := status(dir)
	if err != nil {
		return 1, err
	}
	if Terminal(s["state"]) || s["run_id"] != r["run_id"] {
		return 1, errors.New("Session closed or changed")
	}
	if object(s["baselines"])[key] != nil {
		return 0, nil
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	if projectCommand(r, key) {
		cmd.Dir = str(object(r["policy"])["root"])
	}
	capture := newOutput()
	cmd.Stdout, cmd.Stderr = capture, os.Stderr
	runErr := cmd.Run()
	record := obj{"fingerprint": before, "at": core.Timestamp(), "exit_code": cmd.ProcessState.ExitCode()}
	if kind == "regression" {
		if cmd.ProcessState.ExitCode() != 1 {
			return 1, errors.New("Expected the regression probe to reproduce the defect (exit 1)")
		}
	} else {
		if runErr != nil || capture.n == 0 {
			return 1, errors.New("Baseline requires successful, nonempty stdout")
		}
		record["sha256"] = capture.sum()
	}
	after, err := checkSnapshot(r)
	if err != nil || after != before {
		return 1, errors.New("Worktree changed during baseline")
	}
	l, err := lock(dir)
	if err != nil {
		return 1, err
	}
	defer l.Close()
	current, err := status(dir)
	if err != nil {
		return 1, err
	}
	if rev(s) != rev(current) || current["run_id"] != r["run_id"] {
		return 1, ErrRevisionChanged
	}
	all := object(current["baselines"])
	if all == nil {
		all = obj{}
		current["baselines"] = all
	}
	all[key] = record
	touch(current)
	if err = save(dir, current); err != nil {
		return 1, err
	}
	return 0, event(dir, "session.baseline", "coordinator", obj{"kind": kind, "revision": rev(current)})
}

func currentPass(s obj, key, snapshot string) bool {
	last := object(object(s["verification"])[key])
	return last["state"] == "passed" && last["fingerprint"] == snapshot && number(last["exit_code"], -1) == 0 && number(last["attempt"], -1) == attempt(s)
}

// Only argv supplied in this invocation can run. Validate the entire list first.
func continueChecks(dir string, commands []string) (code int, err error) {
	if err := coordinatorOnly(); err != nil {
		return 1, err
	}
	r, err := readRun(dir)
	if err != nil {
		return 1, err
	}
	if _, err = validateCommands(commands); err != nil {
		return 1, err
	}
	declared := map[string]string{}
	for _, v := range array(r["checks"]) {
		declared[commandKey(str(v))] = str(v)
	}
	for _, c := range commands {
		if declared[commandKey(c)] == "" {
			return 1, errors.New("Undeclared check in continuation")
		}
	}
	s, err := status(dir)
	if err != nil {
		return 1, err
	}
	if Terminal(s["state"]) || s["run_id"] != r["run_id"] {
		return 1, errors.New("Session closed or changed")
	}
	// Only retries of unfinished work count as recovery.
	retry := false
	for _, record := range object(s["verification"]) {
		state := object(record)["state"]
		if state == "running" || state == "failed" {
			retry = true
		}
	}
	if retry {
		if err = event(dir, "checks.resume", "coordinator", obj{"revision": rev(s)}); err != nil {
			return 1, err
		}
	}
	for _, c := range commands {
		argv, _ := agents.Words(c)
		if code, err = runCheck(dir, r, declared[commandKey(c)], argv, true); code != 0 || err != nil {
			return code, err
		}
	}
	s, err = status(dir)
	if err != nil {
		return 1, err
	}
	snapshot, err := checkSnapshot(r)
	if err != nil {
		return 1, err
	}
	if _, pending := checkReport(r, s, snapshot); len(pending) > 0 {
		return 10, nil
	}
	return 0, event(dir, "checks.ready", "coordinator", obj{"revision": rev(s)})
}

// The oracle is supplied at audit time, not by the task being graded.
func auditSession(args []string) int {
	if len(args) < 3 || args[1] != "--" {
		fmt.Fprintln(os.Stderr, "Usage: rkit session audit DIR -- COMMAND ...")
		return 2
	}
	if err := auditTask(args[0], args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, clean(err.Error()))
		if errors.Is(err, errIncorrect) {
			return 1
		}
		return 2
	}
	return 0
}
func auditTask(dir string, argv []string) error {
	if err := coordinatorOnly(); err != nil {
		return err
	}
	r, err := readRun(dir)
	if err != nil {
		return err
	}
	s, err := status(dir)
	if err != nil {
		return err
	}
	before, err := checkSnapshot(r)
	if err != nil {
		return err
	}
	if !measuredTask(r) || s["run_id"] != r["run_id"] || s["state"] != "completed" || before != s["verified_snapshot"] {
		return errors.New("Audit requires the completed task's verified worktree")
	}
	for _, raw := range array(r["checks"]) {
		words, _ := agents.Words(str(raw))
		if slices.Equal(words, argv) {
			return errors.New("Use an independent test for audit")
		}
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	e := cmd.Run()
	outcome := "correct"
	if e != nil {
		if cmd.ProcessState.ExitCode() != 1 {
			return errors.New("Audit inconclusive. Use exit 0 or 1 for a verdict")
		}
		outcome = "incorrect"
	}
	after, err := checkSnapshot(r)
	if err != nil || after != before {
		return errors.New("Worktree changed during audit")
	}
	l, err := lock(dir)
	if err != nil {
		return err
	}
	defer l.Close()
	current, err := status(dir)
	if err != nil {
		return err
	}
	if current["run_id"] != r["run_id"] || rev(current) != rev(s) {
		return ErrRevisionChanged
	}
	if err = event(dir, "task.audit", "coordinator", obj{"outcome": outcome, "fingerprint": before}); err != nil {
		return err
	}
	if outcome == "incorrect" {
		return errIncorrect
	}
	return nil
}

var errIncorrect = errors.New("Independent test rejected the completed task")
