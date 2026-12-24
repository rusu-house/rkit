package run

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/shell"
	"slices"
	"strings"
	"syscall"
)

var proofKinds = []string{"prove", "regression", "equivalent"}

func comparison(k string) bool { return k == "regression" || k == "equivalent" }

func declareProofs(r object, o options) error {
	proofs := object{}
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
	return core.Lock(filepath.Join(dir, ".verify-"+core.Digest(key)+".lock"), false)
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
	r, err := Spec(dir)
	if err != nil {
		return 1, err
	}
	for key, v := range core.Obj(r["proofs"]) {
		words, ok := shell.Words(key)
		if ok && comparison(core.Str(v)) && slices.Equal(words, argv) {
			return captureBaseline(dir, r, key, core.Str(v), argv)
		}
	}
	return 1, errors.New("Specify a declared comparison: session baseline DIR -- COMMAND ...")
}

func captureBaseline(dir string, r object, key, kind string, argv []string) (int, error) {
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
	s, err := Status(dir)
	if err != nil {
		return 1, err
	}
	if Terminal(s["state"]) || s["run_id"] != r["run_id"] {
		return 1, errors.New("Session closed or changed")
	}
	if core.Obj(s["baselines"])[key] != nil {
		return 0, nil
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	if projectCommand(r, key) {
		cmd.Dir = core.Str(core.Obj(r["policy"])["root"])
	}
	capture := newOutput()
	cmd.Stdout, cmd.Stderr = capture, os.Stderr
	id := programID(cmd)
	runErr := cmd.Run()
	record := object{"program": id, "fingerprint": before, "at": core.Timestamp(), "exit_code": cmd.ProcessState.ExitCode()}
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
	current, err := Status(dir)
	if err != nil {
		return 1, err
	}
	if rev(s) != rev(current) || current["run_id"] != r["run_id"] {
		return 1, ErrRevisionChanged
	}
	all := core.Obj(current["baselines"])
	if all == nil {
		all = object{}
		current["baselines"] = all
	}
	all[key] = record
	touch(current)
	if err = save(dir, current); err != nil {
		return 1, err
	}
	return 0, event(dir, "session.baseline", "coordinator", object{"kind": kind, "revision": rev(current)})
}

func validComparison(r, s object, key, snapshot string, last object) bool {
	kind := core.Str(core.Obj(r["proofs"])[key])
	if !comparison(kind) {
		return true
	}
	baseline := core.Obj(core.Obj(s["baselines"])[key])
	original := core.Str(r["original"])
	if original == "" || original == snapshot || baseline["fingerprint"] != original || last["original"] != original || last["proof"] != kind {
		return false
	}
	if kind == "regression" {
		return core.Int(baseline["exit_code"], -1) == 1
	}
	return core.Int(baseline["exit_code"], -1) == 0 && len(core.Str(baseline["sha256"])) == 64 && baseline["sha256"] == last["sha256"]
}

func currentPass(r, s object, key, snapshot string) bool {
	last := core.Obj(core.Obj(s["verification"])[key])
	return validComparison(r, s, key, snapshot, last) && last["state"] == "passed" && last["fingerprint"] == snapshot && core.Int(last["exit_code"], -1) == 0 && core.Int(last["attempt"], -1) == attempt(s)
}

// Only argv supplied in this invocation can run. Validate the entire list first.
func continueChecks(dir string, commands []string) (code int, err error) {
	if err := coordinatorOnly(); err != nil {
		return 1, err
	}
	r, err := Spec(dir)
	if err != nil {
		return 1, err
	}
	if _, err = validateCommands(commands); err != nil {
		return 1, err
	}
	declared := map[string]string{}
	for _, v := range core.Array(r["checks"]) {
		declared[commandKey(core.Str(v))] = core.Str(v)
	}
	for _, c := range commands {
		if declared[commandKey(c)] == "" {
			return 1, errors.New("Undeclared check in continuation")
		}
	}
	s, err := Status(dir)
	if err != nil {
		return 1, err
	}
	if Terminal(s["state"]) || s["run_id"] != r["run_id"] {
		return 1, errors.New("Session closed or changed")
	}
	var batch checkBatch
	for _, c := range commands {
		argv, _ := shell.Words(c)
		if code, err = runCheck(dir, r, declared[commandKey(c)], argv, &batch); code != 0 || err != nil {
			if err != nil {
				return 1, fmt.Errorf("Check %q: %w", c, err)
			}
			fmt.Fprintf(os.Stderr, "Check failed (exit %d): %s\nFix the cause and repeat session continue with the same --check arguments.\n", code, c)
			return code, err
		}
	}
	s, err = Status(dir)
	if err != nil {
		return 1, err
	}
	snapshot, err := checkSnapshot(r)
	if err != nil {
		return 1, err
	}
	if _, pending := checkReport(r, s, snapshot); len(pending) > 0 {
		fmt.Fprintln(os.Stderr, "Required checks still pending:", clean(strings.Join(pending, ", ")))
		return 10, nil
	}
	if batch.skipped > 0 {
		fmt.Fprintf(os.Stderr, "Skipped %d previously passed checks on this worktree.\n", batch.skipped)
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
	return core.Digest(fmt.Sprintf("%d:%d", st.Dev, st.Ino))
}

// Preserve identities across retries, including when a later launch fails.
// An empty identity means the program could not be identified.
func rememberProbe(s object, key string, previous object) {
	if previous == nil || previous["launched"] == false {
		return
	}
	history := core.Obj(s["previous_programs"])
	if history == nil {
		history = object{}
		s["previous_programs"] = history
	}
	ids := core.Obj(history[key])
	if ids == nil {
		ids = object{}
		history[key] = ids
	}
	ids[core.Str(previous["program"])] = true
}

func sameProbe(r, s object, check string, argv []string, id string) bool {
	words, ok := shell.Words(check)
	if !ok || len(words) == 0 || len(argv) == 0 || !slices.Equal(words[1:], argv[1:]) {
		return false
	}
	ids := core.Obj(core.Obj(s["previous_programs"])[check])
	if ids[""] == true || ids[id] == true || (id == "" && len(ids) > 0) {
		return true
	}
	// Today's PATH cannot establish which program an unidentified record ran.
	for _, group := range []string{"verification", "baselines"} {
		if record, ok := core.Obj(s[group])[check]; ok {
			if core.Obj(record)["launched"] == false {
				continue
			}
			previous := core.Str(core.Obj(record)["program"])
			if previous == "" || id == "" || previous == id {
				return true
			}
		}
	}
	if words[0] == argv[0] {
		return true
	}
	cwd := core.Str(r["cwd"])
	if projectCommand(r, check) {
		cwd = core.Str(core.Obj(r["policy"])["root"])
	}
	cmd := exec.Command(words[0])
	cmd.Dir = cwd
	return id != "" && programID(cmd) == id
}

// The oracle is supplied at audit time, not by the task being graded.
func auditSession(args []string) int {
	spec, _ := Session.Child("audit")
	dir, argv, err := parseCommand(args, spec)
	if err == nil && len(argv) == 0 {
		err = errors.New("Usage: rkit session audit DIR -- COMMAND ...")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if err := auditTask(dir, argv); err != nil {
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
	r, err := Spec(dir)
	if err != nil {
		return err
	}
	s, err := Status(dir)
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
	cmd := exec.Command(argv[0], argv[1:]...)
	id := programID(cmd)
	for _, raw := range core.Array(r["checks"]) {
		if sameProbe(r, s, core.Str(raw), argv, id) {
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
	current, err := Status(dir)
	if err != nil {
		return err
	}
	if current["run_id"] != r["run_id"] || rev(current) != rev(s) {
		return ErrRevisionChanged
	}
	if err = event(dir, "task.audit", "coordinator", object{"outcome": outcome, "fingerprint": before}); err != nil {
		return err
	}
	if outcome == "incorrect" {
		return errIncorrect
	}
	return nil
}

var errIncorrect = errors.New("Independent test rejected the completed task")
