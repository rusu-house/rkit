package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"rkit/internal/core"
	"strconv"
	"time"
	"unicode/utf8"
)

// Match causes instead of localized text when deciding whether to retry.
var (
	ErrRevisionChanged    = errors.New("Session revision changed. Reload status and retry.")
	ErrRetryLimit         = errors.New("Retry limit reached (max_attempts)")
	ErrCoordinationWorker = errors.New("Coordination sessions cannot own worker leases or attempts")
)

func change(cmd, dir string, o options) (obj, error) {
	var worker any
	var err error
	if o.text("--worker-json") != "" || cmd == "set-worker" {
		worker, err = core.DecodeJSON([]byte(o.text("--worker-json")))
		if err != nil {
			return nil, err
		}
	}
	s, err := changeLocked(cmd, dir, o, worker)
	if err == nil && cmd != "heartbeat" {
		err = ReconcileParent(dir)
	}
	return s, err
}

// Terminal coordination changes take the ledger lock before the run lock.
// Child writers must drop their run lock before reconciling their parent.
func changeLocked(cmd, dir string, o options, worker any) (obj, error) {
	target := o.text("--state")
	if cmd == "update" || cmd == "checkpoint" {
		r, err := readRun(dir)
		if err != nil {
			return nil, err
		}
		if mode(r) == "coordination" && Terminal(target) {
			ledger, e := lock(filepath.Dir(filepath.Clean(dir)))
			if e != nil {
				return nil, e
			}
			defer ledger.Close()
		}
	}
	guard, err := lock(dir)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	r, err := readRun(dir)
	if err != nil {
		return nil, err
	}
	if mode(r) != "execution" {
		if cmd == "heartbeat" {
			return nil, errors.New("coordination sessions do not own worker heartbeats")
		}
		if cmd == "set-worker" {
			return nil, errors.New("coordination sessions cannot be assigned to a worker")
		}
	}
	s, err := status(dir)
	if err != nil {
		return nil, err
	}
	// Check under the same lock as the write. A late reply must not replace
	// a newer assignment or append an event for a rejected update.
	if o.has("--expected-revision") && o.number("--expected-revision", 0) != rev(s) {
		return nil, ErrRevisionChanged
	}
	actor := o.get("--actor", "coordinator")
	var d display
	switch cmd {
	case "heartbeat":
		return s, heartbeat(dir, s, actor, o.number("--lease-seconds", 21600))
	case "set-worker":
		err = setWorker(dir, s, actor, worker, o.has("--replace"))
	default:
		if cmd == "checkpoint" {
			d = display{o.all("--done"), o.all("--evidence"), o.all("--blocker"), o.text("--decision-needed")}
		}
		err = transition(dir, r, s, o, worker, nil)
	}
	if err == nil {
		err = progress(dir, s, d)
	}
	return s, err
}

func setWorker(dir string, s obj, actor string, worker any, replace bool) error {
	before := object(s["worker"])
	if Terminal(s["state"]) {
		return fmt.Errorf("terminal session cannot be assigned to %s", str(object(worker)["name"]))
	}
	if truth(before["assignment_id"]) && !reflect.DeepEqual(before["assignment_id"], object(worker)["assignment_id"]) && !replace {
		return fmt.Errorf("Session assigned to %s (%s). Use --replace to take over.", str(before["name"]), str(before["assignment_id"]))
	}
	if !reflect.DeepEqual(nullable(s["worker"]), worker) {
		delete(s, "context_release")
	}
	s["worker"] = worker
	touch(s)
	if err := save(dir, s); err != nil {
		return err
	}
	return event(dir, "worker.dispatch", actor, obj{"state": s["state"], "worker": worker, "revision": rev(s)})
}

func lease(s obj, owner, actor string, now time.Time, seconds int64) error {
	if seconds > 8300000000000 || seconds < -8400000000000 {
		return errors.New("Lease duration out of range")
	}
	expiry := time.Unix(now.Unix()+seconds, 0).UTC()
	if expiry.Year() > 262142 || expiry.Year() < -262143 {
		return errors.New("Lease duration out of range")
	}
	if owner != actor {
		s["lease_generation"] = number(s["lease_generation"], 0) + 1
	}
	s["lease_owner"], s["lease_expires_at"] = actor, stamp(expiry)
	return nil
}
func heartbeat(dir string, s obj, actor string, seconds int64) error {
	if Terminal(s["state"]) {
		return nil
	}
	owner := str(s["lease_owner"])
	if owner != "" && owner != actor {
		return fmt.Errorf("session lease is owned by %s", owner)
	}
	now := time.Now()
	if err := lease(s, owner, actor, now, seconds); err != nil {
		return err
	}
	s["actor"], s["updated_at"], s["heartbeat_at"] = actor, stamp(now), stamp(now)
	switch object(s["stalled"])["kind"] {
	case "silent", "unattended":
		return saveSettled(dir, s, actor)
	}
	return save(dir, s)
}

func transition(dir string, r, s obj, o options, worker any, outcome obj) error {
	target, actor := o.text("--state"), o.text("--actor")
	seconds, increment := o.number("--lease-seconds", 0), o.has("--increment-attempt")
	if mode(r) == "coordination" {
		if seconds > 0 || increment || worker != nil {
			return ErrCoordinationWorker
		}
		if Terminal(target) {
			children, err := terminalChildren(dir, s, target, o.has("sweep"))
			if err != nil {
				return err
			}
			s["children"] = children
		}
	}
	if target == "completed" && increment && r["checks"] != nil {
		return errors.New("Start a new attempt and verify its checks before completing it")
	}
	if target == "completed" && r["checks"] != nil {
		if s["state"] == target {
			return errors.New("Verified session already completed")
		}
		if err := requireChecks(r, s); err != nil {
			return err
		}
	}
	if Terminal(s["state"]) && s["state"] != target {
		return fmt.Errorf("Cannot transition a terminal session from %s to %s", s["state"], target)
	}
	now := time.Now()
	at := stamp(now)
	owner := str(s["lease_owner"])
	if truth(s["lease_expires_at"]) {
		until := ParseTime(s["lease_expires_at"])
		if until.IsZero() {
			return errors.New("Cannot parse lease expiry")
		}
		if owner != "" && owner != actor && actor != "hook" && until.After(now) {
			return fmt.Errorf("%s holds an active lease", owner)
		}
	}
	s["lease_owner"], s["lease_expires_at"] = nil, nil
	if seconds > 0 && !Terminal(target) {
		if err := lease(s, owner, actor, now, seconds); err != nil {
			return err
		}
	}
	var archived obj
	if increment {
		next := attempt(s) + 1
		if next > number(object(r["retry_policy"])["max_attempts"], next) {
			return ErrRetryLimit
		}
		entry, err := archive(dir, s, at)
		if err != nil {
			return err
		}
		if entry != nil {
			listed := false
			for _, a := range array(s["attempts"]) {
				if number(object(a)["attempt"], -1) == number(entry["attempt"], -1) {
					listed = true
					break
				}
			}
			if !listed {
				s["attempts"] = append(array(s["attempts"]), entry)
				archived = entry
			}
		}
		for _, key := range []string{"context_release", "followup_request", "report_evidence", "outcome_prompted"} {
			delete(s, key)
		}
		s["attempt"] = next
	}
	if worker != nil {
		s["worker"] = worker
	}
	s["actor"], s["state"], s["summary"], s["next_action"] = actor, target, clean(o.text("--summary")), clean(o.text("--next-action"))
	s["updated_at"], s["heartbeat_at"], s["revision"] = at, at, rev(s)+1
	if outcome == nil {
		delete(s, "outcome")
	} else {
		s["outcome"] = outcome
	}
	if err := saveSettled(dir, s, actor); err != nil {
		return err
	}
	if archived != nil {
		if err := event(dir, "attempt.archived", actor, obj{"attempt": archived["attempt"], "state": archived["state"], "report": truth(archived["report"]), "revision": rev(s)}); err != nil {
			return err
		}
	}
	return transitionEvent(dir, s, "")
}
func transitionEvent(dir string, s obj, blocker string) error {
	fields := obj{"state": s["state"], "summary": s["summary"], "next_action": s["next_action"], "attempt": s["attempt"], "revision": rev(s)}
	if s["state"] == "completed" && s["observation"] != nil {
		fields["observation"] = s["observation"]
	}
	if outcome := object(s["outcome"]); outcome != nil {
		fields["outcome"] = outcome["value"]
		fields["outcome_complete"] = outcome["complete"]
		fields["outcome_prompted"] = reflect.DeepEqual(s["outcome_prompted"], outcome["key"])
		fields["outcome_verified"] = outcome["verified"]
		fields["outcome_unverified"] = outcome["unverified"]
	}
	if blocker != "" {
		fields["blocker"] = core.Sanitize(blocker, 1500)
	}
	return event(dir, "run.transition", str(s["actor"]), fields)
}

func archive(dir string, s obj, at string) (obj, error) {
	n := attempt(s)
	if n < 1 {
		return nil, nil
	}
	dest := filepath.Join(dir, "attempts", strconv.FormatInt(n, 10))
	outcome := filepath.Join(dest, "outcome.json")
	if regular(outcome) {
		return core.Object(outcome)
	}
	for _, d := range []string{filepath.Dir(dest), dest} {
		if err := core.PrivateDir(d); err != nil {
			return nil, err
		}
	}
	archived := filepath.Join(dest, "report.md")
	if current := filepath.Join(dir, "report.md"); regular(current) {
		if err := os.Rename(current, archived); err != nil {
			return nil, err
		}
	}
	if path := filepath.Join(dir, "progress.md"); regular(path) {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(data) {
			return nil, errors.New("stream did not contain valid UTF-8")
		}
		if err := core.AtomicText(filepath.Join(dest, "progress.md"), data); err != nil {
			return nil, err
		}
	}
	var report any
	if regular(archived) {
		report = archived
	}
	worker := obj{}
	for _, k := range []string{"name", "kind", "model", "role", "profile", "pane_id"} {
		worker[k] = object(s["worker"])[k]
	}
	entry := obj{"attempt": n, "worker": worker, "actor": s["actor"], "state": s["state"], "summary": s["summary"], "next_action": s["next_action"], "report": report, "ended_at": at}
	return entry, core.AtomicJSON(outcome, entry)
}

func Update(dir string, opts map[string][]string) (map[string]any, error) {
	return change("update", dir, opts)
}

// Checkpoint records progress and evidence in the same locked state change.
func Checkpoint(dir string, opts map[string][]string) (map[string]any, error) {
	return change("checkpoint", dir, opts)
}
