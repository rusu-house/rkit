package dispatch

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/run"
	"rkit/internal/shell"
	"strings"
	"time"
)

var ErrRunChanged = errors.New("Session changed before assignment")
var ErrNotAssignable = errors.New("Cannot assign a worker in session state")
var errWrongAssignment = errors.New("Cannot dispatch. Assignment changed.")

func livePhase(w object) bool {
	return has(core.Str(w["dispatch_phase"]), "reserved", "placement-pending", "pane-created", "started", "assigned")
}
func unread(w object) bool { return has(core.Str(w["dispatch_phase"]), "pane-created", "started") }
func pickedUp(s object, assignment any) bool {
	bound := core.Obj(s["worker_session"])
	return core.Str(assignment) != "" && core.Obj(s["worker"])["assignment_id"] == assignment && core.Truth(bound["session_id"]) && bound["assignment_id"] == assignment
}
func dispatchable(s object) error {
	if !has(core.Str(s["state"]), "queued", "running", "waiting") && !(s["state"] == "blocked" && unread(core.Obj(s["worker"]))) {
		return fmt.Errorf("%w %s", ErrNotAssignable, cmp.Or(core.Str(s["state"]), "unknown"))
	}
	return nil
}
func statusDirs(ledger string) []string {
	entries, _ := os.ReadDir(ledger)
	var dirs []string
	for _, e := range entries {
		path := filepath.Join(ledger, e.Name())
		if core.IsFile(filepath.Join(path, "status.json")) {
			dirs = append(dirs, path)
		}
	}
	return dirs
}
func stale(stamp string) bool {
	t, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		t, err = time.Parse("2006-01-02T15:04:05", stamp)
	}
	return err == nil && time.Since(t) >= 301*time.Second
}
func liveWriter(dir, target string) (string, error) {
	target, err := core.Absolute(target)
	if err != nil {
		return "", err
	}
	for _, other := range statusDirs(filepath.Dir(dir)) {
		path, err := core.Absolute(other)
		if err != nil {
			return "", err
		}
		if path == dir {
			continue
		}
		s, err := run.Status(other)
		if err != nil {
			continue
		}
		w := core.Obj(s["worker"])
		if run.Terminal(s["state"]) || !core.Truth(w["write"]) || !livePhase(w) || core.Str(w["cwd"]) == "" {
			continue
		}
		if w["dispatch_phase"] == "reserved" && !core.Truth(w["pane_id"]) && stale(core.Str(s["updated_at"])) {
			continue
		}
		held, err := core.Absolute(core.Str(w["cwd"]))
		if err != nil {
			return "", err
		}
		if core.Within(target, held) || core.Within(held, target) {
			return cmp.Or(core.Str(w["name"]), filepath.Base(other)), nil
		}
	}
	return "", nil
}

func claim(dir string) (*os.File, error) {
	f, err := lock(run.DispatchLockPath(dir), 0)
	if err != nil {
		return nil, fmt.Errorf("worker dispatch already claimed: %w", err)
	}
	return f, nil
}

func stateLock(dir string) (*os.File, error) {
	return lock(filepath.Join(dir, ".state.lock"), 10*time.Second)
}

func (r request) reserve(meta, before, w object) error {
	if core.Truth(w["write"]) {
		f, err := lock(filepath.Join(filepath.Dir(r.dir), ".writers.lock"), 10*time.Second)
		if err != nil {
			return fmt.Errorf("dispatch already claimed: .writers.lock: %w", err)
		}
		defer f.Close()
		cwd := core.Str(w["cwd"])
		owner, err := liveWriter(r.dir, cwd)
		if err != nil {
			return err
		}
		if owner != "" {
			return fmt.Errorf("%s holds write access to %s", owner, cwd)
		}
	}
	route := core.Obj(w["routing"])
	summary := cmp.Or(r.Get("--reserve-summary"), core.Str(route["reserve_summary"]), "reserving {role} attempt {attempt}")
	summary = strings.NewReplacer("{role}", r.role, "{attempt}", fmt.Sprint(core.Int(before["attempt"], 0)+1)).Replace(summary)
	next := cmp.Or(core.Str(route["reserve_next_action"]), "start the worker and check its acceptance criteria")
	guard, err := stateLock(r.dir)
	if err != nil {
		return err
	}
	s, err := run.Status(r.dir)
	if err == nil {
		if core.Int(s["revision"], 0) != core.Int(before["revision"], 0) || dispatchable(s) != nil || core.Truth(s["followup_request"]) {
			err = ErrRunChanged
		} else {
			err = run.Reserve(r.dir, meta, s, w, summary, next)
		}
	}
	guard.Close()
	if err == nil && core.Truth(meta["parent_run_dir"]) {
		if _, err = run.Reconcile(r.dir); err != nil {
			return errors.New(strings.TrimSpace(core.Sanitize(err.Error(), 1000)))
		}
	}
	return err
}

// Hold the state lock while checking for late receipts. A hook can bind the
// session while Herdr is still returning the result of a failed delivery.
func failureNote(dir string, w object, expected *int64, summary, next, reason string) (bool, error) {
	guard, err := stateLock(dir)
	if err != nil {
		return false, err
	}
	defer guard.Close()
	s, err := run.Status(dir)
	if err != nil {
		return false, err
	}
	current := core.Obj(s["worker"])
	if w != nil && pickedUp(s, w["assignment_id"]) {
		return true, nil
	}
	if run.Terminal(s["state"]) || expected != nil && core.Int(s["revision"], 0) != *expected {
		return false, nil
	}
	state := core.Str(s["state"])
	if w != nil {
		if current["assignment_id"] != w["assignment_id"] || current["dispatch_phase"] == "assigned" {
			return false, nil
		}
		state = "blocked"
	}
	if err = run.Note(dir, s, state, summary, next, reason, w != nil); err != nil {
		return false, err
	}
	key := "dispatch:start-failed:" + fmt.Sprint(s["revision"])
	_, _, err = run.Store(s, "worker", "attention", key, "Read "+dir+"/status.json and progress.md.", "")
	if err == nil {
		err = core.AtomicJSON(filepath.Join(dir, "status.json"), s)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Cannot notify inbox:", core.Sanitize(err.Error(), 300))
	}
	guard.Close()
	if err := run.ReconcileParent(dir); err != nil {
		fmt.Fprintln(os.Stderr, "Cannot update the parent work record:", core.Sanitize(err.Error(), 300))
	}
	run.NotifyInbox()
	return false, nil
}
func failedStart(dir string, expected *int64, summary string, reason error) {
	next := "Fix the cause, then retry rkit worker start " + shell.Quote(dir) + " with the same arguments."
	if _, err := failureNote(dir, nil, expected, summary, next, reason.Error()); err != nil {
		fmt.Fprintln(os.Stderr, "Cannot record startup failure:", core.Sanitize(err.Error(), 300))
	}
}
