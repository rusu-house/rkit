package run

import (
	"errors"
	"path/filepath"
	"rkit/internal/core"
)

// FinishNative publishes only a current assignment's report. Verification
// still runs against the coordinator's tree, after any edits are integrated.
func FinishNative(dir, id, report string, failure error) error {
	guard, err := lock(dir)
	if err != nil {
		return err
	}
	defer guard.Close()
	r, err := readRun(dir)
	if err != nil {
		return err
	}
	s, err := status(dir)
	if err != nil {
		return err
	}
	w := object(s["worker"])
	actor := "worker:" + id
	if r["run_id"] != s["run_id"] || s["state"] != "running" || s["lease_owner"] != actor || w["executor"] != "native" || w["assignment_id"] != id {
		return ErrRevisionChanged
	}
	summary, next := "Agent returned a report", "Inspect report.md and the checkout, integrate edits, then verify the original worktree"
	if failure == nil {
		if report == "" {
			return errors.New("Empty agent report")
		}
		// A coordinator killed just after writing report.md can finish this
		// assignment without another model call. Never trust a stray report.
		w["pending_report_sha256"] = digest(report)
		touch(s)
		if err := save(dir, s); err != nil {
			return err
		}
		failure = core.AtomicText(filepath.Join(dir, "report.md"), []byte(report))
	}
	delete(w, "pending_report_sha256")
	if failure != nil {
		summary, next = "Agent failed: "+failure.Error(), "Inspect the checkout before retrying worker exec"
		if w["write"] == true {
			next += " with --retry in a fresh copy"
		}
	} else {
		w["report_sha256"] = digest(report)
	}
	opts := options{"--state": {"blocked"}, "--actor": {actor}, "--summary": {summary}, "--next-action": {next}}
	if err = transition(dir, r, s, opts, nil, nil); err != nil {
		return err
	}
	return errors.Join(failure, progress(dir, s, display{}))
}
