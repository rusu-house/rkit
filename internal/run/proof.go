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
	"syscall"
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
	id := programID(cmd)
	runErr := cmd.Run()
	record := obj{"program": id, "fingerprint": before, "at": core.Timestamp(), "exit_code": cmd.ProcessState.ExitCode()}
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

func validComparison(r, s obj, key, snapshot string, last obj) bool {
	kind := str(object(r["proofs"])[key])
	if !comparison(kind) {
		return true
	}
	baseline := object(object(s["baselines"])[key])
	original := str(r["original"])
	if original == "" || original == snapshot || baseline["fingerprint"] != original || last["original"] != original || last["proof"] != kind {
		return false
	}
	if kind == "regression" {
		return number(baseline["exit_code"], -1) == 1
	}
	return number(baseline["exit_code"], -1) == 0 && len(str(baseline["sha256"])) == 64 && baseline["sha256"] == last["sha256"]
}

func currentPass(r, s obj, key, snapshot string) bool {
	last := object(object(s["verification"])[key])
	return validComparison(r, s, key, snapshot, last) && last["state"] == "passed" && last["fingerprint"] == snapshot && number(last["exit_code"], -1) == 0 && number(last["attempt"], -1) == attempt(s)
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
	return 0, nil
}

// Persist an opaque executable identity at verification time. A later
// audit can run under a different PATH, including through a symlink.
func programID(cmd *exec.Cmd) string {
	file := cmd.Path
	if file == "" || cmd.Err != nil {
		return ""
	}
	if cmd.Dir != "" && !filepath.IsAbs(file) {
		file = filepath.Join(cmd.Dir, file)
	}
	info, err := os.Stat(file)
	if err != nil {
		return ""
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return digest(fmt.Sprintf("%d:%d", st.Dev, st.Ino))
}

// Preserve identities across retries, including when a later launch fails.
// An empty identity means a legacy execution could not be identified.
func rememberProbe(s obj, key string, previous obj) {
	if previous == nil || previous["launched"] == false {
		return
	}
	history := object(s["previous_programs"])
	if history == nil {
		history = obj{}
		s["previous_programs"] = history
	}
	ids := object(history[key])
	if ids == nil {
		ids = obj{}
		history[key] = ids
	}
	ids[str(previous["program"])] = true
}

func sameProbe(r, s obj, check string, argv []string, id string) bool {
	words, ok := agents.Words(check)
	if !ok || len(words) == 0 || len(argv) == 0 || !slices.Equal(words[1:], argv[1:]) {
		return false
	}
	ids := object(object(s["previous_programs"])[check])
	if ids[""] == true || ids[id] == true || (id == "" && len(ids) > 0) {
		return true
	}
	// Legacy records cannot establish independence by resolving today's PATH.
	for _, group := range []string{"verification", "baselines"} {
		if record, ok := object(s[group])[check]; ok {
			if object(record)["launched"] == false {
				continue
			}
			previous := str(object(record)["program"])
			if previous == "" || id == "" || previous == id {
				return true
			}
		}
	}
	if words[0] == argv[0] {
		return true
	}
	cwd := str(r["cwd"])
	if projectCommand(r, check) {
		cwd = str(object(r["policy"])["root"])
	}
	cmd := exec.Command(words[0])
	cmd.Dir = cwd
	return id != "" && programID(cmd) == id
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
	if !measuredTask(r, s) || s["run_id"] != r["run_id"] || s["state"] != "completed" || before != s["verified_snapshot"] {
		return errors.New("Audit requires the completed task's verified worktree")
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	id := programID(cmd)
	for _, raw := range array(r["checks"]) {
		if sameProbe(r, s, str(raw), argv, id) {
			return errors.New("Use an independent test for audit")
		}
	}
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
