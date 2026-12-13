package run

import (
	"ai-harness/internal/core"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"
)

func Progress(dir string, s obj) error { return progress(dir, s, display{}) }
func SetWorker(dir string, w obj) error {
	guard, err := lock(dir)
	if err != nil {
		return err
	}
	err = dispatchWorker(dir, w)
	guard.Close()
	if err != nil {
		return err
	}
	return ReconcileParent(dir)
}
func dispatchWorker(dir string, w obj) error {
	r, err := readRun(dir)
	if err != nil {
		return err
	}
	if mode(r) != "execution" {
		return errors.New("coordination sessions cannot be assigned to a worker")
	}
	s, err := status(dir)
	if err != nil {
		return err
	}
	if err := setWorker(dir, s, "hook", w, false); err != nil {
		return err
	}
	return Progress(dir, s)
}

// Reserve and Note are part of a larger dispatch transaction. Their caller
// holds the state lock and passes the records read under that lock.
func Reserve(dir string, r, s, w obj, summary, action string) error {
	o := options{"--actor": {"hook"}, "--state": {"running"}, "--summary": {summary}, "--next-action": {action}, "--increment-attempt": {""}}
	if err := transition(dir, r, s, o, w, nil); err != nil {
		return err
	}
	return Progress(dir, s)
}

func Note(dir string, s obj, state, summary, nextAction, blocker string, releaseLease bool) error {
	if s == nil {
		return errors.New("Session status must be a JSON object")
	}
	if releaseLease {
		s["lease_owner"], s["lease_expires_at"] = nil, nil
	}
	delete(s, "outcome")
	touch(s)
	s["actor"], s["state"], s["summary"], s["next_action"] = "hook", state, clean(summary), clean(nextAction)
	if err := saveSettled(dir, s, "hook"); err != nil {
		return err
	}
	if err := transitionEvent(dir, s, blocker); err != nil {
		return err
	}
	var d display
	if blocker != "" {
		d.evidence = []string{blocker}
	}
	return progress(dir, s, d)
}

func MonitorEvent(dir string, observed obj, summary, action, target string) (bool, error) {
	guard, err := lock(dir)
	if err != nil {
		return false, err
	}
	defer guard.Close()
	s, err := status(dir)
	if err != nil {
		return false, err
	}
	if s["state"] != "queued" || attempt(s) != attempt(observed) || truth(object(s["worker"])["name"]) {
		return false, nil
	}
	body := summary + "\n" + action + "\nEvidence: " + filepath.Join(dir, "pr-watch", "events.jsonl")
	if _, _, err := Store(s, "worker", "note", "pr-watch:"+digest(body), body, ""); err != nil {
		return false, err
	}
	if target == "" {
		return true, save(dir, s)
	}
	r, err := readRun(dir)
	if err != nil {
		return false, err
	}
	o := options{"--state": {target}, "--actor": {"hook"}, "--summary": {summary}, "--next-action": {action}, "--increment-attempt": {""}}
	if err := transition(dir, r, s, o, nil, nil); err != nil {
		return false, err
	}
	return true, Progress(dir, s)
}
func MonitorDispatchError(dir string, previous obj, reason string) (bool, error) {
	guard, err := lock(dir)
	if err != nil {
		return false, err
	}
	defer guard.Close()
	s, err := status(dir)
	if err != nil {
		return false, err
	}
	if attempt(s) != attempt(previous)+1 {
		return false, nil
	}
	phase := str(object(s["worker"])["dispatch_phase"])
	reason = core.Sanitize(reason, 300)
	body := fmt.Sprintf("CI manager dispatch interrupted (%s): %s. Check %s.", phase, reason, dir)
	if _, _, err := Store(s, "worker", "note", fmt.Sprintf("pr-watch:dispatch:%d", attempt(s)), body, ""); err != nil {
		return false, err
	}
	if err := save(dir, s); err != nil {
		return false, err
	}
	return true, event(dir, "worker.dispatch_interrupted", "hook", obj{"dispatch_phase": phase, "error": reason, "revision": rev(s)})
}

func Reopen(dir string, o options) (obj, error) {
	trigger, err := core.DecodeJSON([]byte(o.get("--trigger-json", "{}")))
	if err != nil {
		return nil, err
	}
	for _, p := range []string{filepath.Join(filepath.Dir(filepath.Dir(dir)), ".panes.lock"), filepath.Join(dir, ".dispatch.lock")} {
		f, e := core.Lock(p, false)
		if e != nil {
			return nil, e
		}
		defer f.Close()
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
	if mode(r) != "execution" || truth(r["parent_run_dir"]) {
		return nil, errors.New("only standalone execution sessions can be reopened")
	}
	s, err := status(dir)
	if err != nil {
		return nil, err
	}
	if o.has("--expected-revision") && o.number("--expected-revision", 0) != rev(s) {
		return nil, ErrRevisionChanged
	}
	if truth(s["followup_request"]) && object(s["followup_request"])["outcome"] != "received" {
		return nil, errors.New("Follow-up delivery unconfirmed. Keep the current session owner.")
	}
	if object(s["worker"])["dispatch_phase"] == "placement-pending" {
		return nil, errors.New("Worker tab creation unconfirmed. Check placement before resolving the reservation.")
	}
	previous := str(s["state"])
	if previous != "completed" && previous != "blocked" {
		return nil, fmt.Errorf("session state %s cannot be reopened", previous)
	}
	at := core.Timestamp()
	entry, err := archive(dir, s, at)
	if err != nil {
		return nil, err
	}
	if entry != nil && !slices.ContainsFunc(array(s["attempts"]), func(v any) bool { return attempt(object(v)) == attempt(entry) }) {
		s["attempts"] = append(array(s["attempts"]), entry)
	}
	budget := attempt(s) + max(1, o.number("--extra-attempts", 1))
	policy := object(r["retry_policy"])
	if number(policy["max_attempts"], 0) < budget {
		if policy == nil {
			policy = obj{}
			r["retry_policy"] = policy
		}
		policy["max_attempts"] = budget
		if err := core.AtomicJSON(filepath.Join(dir, "run.json"), r); err != nil {
			return nil, err
		}
	}
	actor := o.text("--actor")
	maps.Copy(s, obj{"state": "queued", "actor": actor, "summary": clean(o.text("--summary")), "next_action": clean(o.text("--next-action")), "updated_at": at, "heartbeat_at": at, "lease_owner": nil, "lease_expires_at": nil, "revision": rev(s) + 1, "worker": obj{}})
	for _, k := range []string{"worker_session", "context_release", "followup_request", "outcome", "outcome_prompted"} {
		delete(s, k)
	}
	if err := saveSettled(dir, s, actor); err != nil {
		return nil, err
	}
	fields := obj{"state": "queued", "previous_state": previous, "attempt": s["attempt"], "max_attempts": policy["max_attempts"], "trigger": trigger, "revision": rev(s)}
	if err := event(dir, "run.reopened", actor, fields); err != nil {
		return nil, err
	}
	line := fmt.Sprintf("Reopened from %s by %s.", previous, core.Sanitize(str(object(trigger)["type"]), 100))
	return s, progress(dir, s, display{done: []string{}, blockers: []string{}, evidence: []string{line}})
}

func ContextReleased(s obj) bool {
	release := object(s["context_release"])
	id, err := ContextIdentity(s)
	at, e := time.Parse(time.RFC3339Nano, str(release["released_at"]))
	return err == nil && e == nil && s["state"] == "completed" && release["actor"] == "coordinator" && number(release["version"], 0) == 1 && reflect.DeepEqual(release["revision"], s["revision"]) && reflect.DeepEqual(id, release["identity"]) && str(release["reason"]) != "" && !at.After(time.Now())
}
func preserve(dir, target string, s obj) error {
	if err := save(target, s); err != nil {
		return err
	}
	for _, name := range []string{"report.md", "progress.md"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if err := core.AtomicText(filepath.Join(target, name), data); err != nil {
			return err
		}
	}
	return nil
}
func removeReport(dir string) error {
	err := os.Remove(filepath.Join(dir, "report.md"))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
