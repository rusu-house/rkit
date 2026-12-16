package run

import (
	"errors"
	"path/filepath"
	"reflect"
	"rkit/internal/core"
	"slices"
)

// A follow-up invalidates the existing report. Preserve the child and closed
// parent snapshots before moving either run out of its completed state.
func PrepareFollowup(dir string, expectedRevision int64, identity object, brief string, reopenParent bool) (object, error) {
	return prepareFollowup(dir, expectedRevision, identity, brief, reopenParent, nil)
}

// PrepareExternalReview preserves the same round history without claiming delivery to a pane.
func PrepareExternalReview(dir string, expectedRevision int64, brief string, next object) (object, error) {
	if next == nil {
		return nil, errors.New("Missing review assignment")
	}
	return prepareFollowup(dir, expectedRevision, nil, brief, true, next)
}
func prepareFollowup(dir string, expectedRevision int64, identity object, brief string, reopenParent bool, external object) (object, error) {
	r, err := Spec(dir)
	if err != nil {
		return nil, err
	}
	parent, err := ParentDir(dir, r)
	if err != nil {
		return nil, err
	}
	var ps object
	if parent != "" {
		p, err := lock(parent)
		if err != nil {
			return nil, err
		}
		defer p.Close()
		if ps, err = openParent(parent, reopenParent); err != nil {
			return nil, err
		}
	}
	guard, err := lock(dir)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	s, err := Status(dir)
	if err != nil {
		return nil, err
	}
	if rev(s) != expectedRevision {
		return nil, errNoFollowup
	}
	if err := followable(dir, r, s, ps, identity, external != nil); err != nil {
		return nil, err
	}
	token, err := core.UUID()
	if err != nil {
		return nil, err
	}
	archived := filepath.Join(dir, "followups", token)
	if err := core.PrivateDir(archived); err != nil {
		return nil, err
	}
	if err := preserve(dir, archived, s); err != nil {
		return nil, err
	}
	if ps["state"] == "completed" {
		if err := preserve(parent, filepath.Join(archived, "parent"), ps); err != nil {
			return nil, err
		}
	}
	requestFollowup(s, object{"token": token, "requested_at": core.Timestamp(), "brief": brief, "archive": archived}, external)
	d := display{evidence: []string{archived}}
	if parent != "" {
		if err := followupParent(parent, ps, dir, r, s, d); err != nil {
			return nil, err
		}
	}
	if err := saveSettled(dir, s, "coordinator"); err != nil {
		return nil, err
	}
	if err := removeReport(dir); err != nil {
		return nil, err
	}
	if err := progress(dir, s, d); err != nil {
		return nil, err
	}
	return s, event(dir, "worker.followup_requested", "coordinator", object{"request": s["followup_request"], "revision": rev(s)})
}

var errNoFollowup = errors.New("Cannot safely send a follow-up to this session")

func followable(dir string, r, s, parent, identity object, external bool) error {
	outcome := core.Obj(s["followup_request"])["outcome"]
	if mode(r) != "execution" || !slices.Contains([]string{"completed", "blocked", "waiting"}, core.Str(s["state"])) || outcome == "pending" || outcome == "uncertain" {
		return errNoFollowup
	}
	if child := core.Obj(parent["children"])[core.Str(r["run_id"])]; core.Truth(child) && core.Obj(child)["run_dir"] != core.RealPath(dir) {
		return errors.New("Child identity differs from the parent record")
	}
	if !external {
		return deliveredTo(s, identity)
	}
	trigger := core.Obj(r["trigger"])
	if trigger["external"] != true || trigger["type"] != "local.review" || parent == nil || core.Obj(s["worker"])["external"] != true || s["state"] != "completed" {
		return errors.New("Expected a completed external review")
	}
	return nil
}

func openParent(dir string, reopen bool) (object, error) {
	s, err := Status(dir)
	if err != nil {
		return nil, err
	}
	switch state := core.Str(s["state"]); {
	case state == "failed" || state == "cancelled":
		return nil, errors.New("Cannot reopen a failed or cancelled parent")
	case state == "completed" && !reopen:
		return nil, errors.New("Specify --reopen-parent for a completed parent")
	case !slices.Contains(states, state):
		return nil, errors.New("Cannot verify parent session state")
	}
	return s, nil
}

// deliveredTo requires the same worker conversation that received the assignment.
func deliveredTo(s, identity object) error {
	current, err := ContextIdentity(s)
	if err != nil || !reflect.DeepEqual(current, identity) {
		return errNoFollowup
	}
	session, worker := core.Obj(s["worker_session"]), core.Obj(s["worker"])
	if !core.Truth(session["session_id"]) || !reflect.DeepEqual(session["assignment_id"], worker["assignment_id"]) || worker["dispatch_phase"] != "assigned" {
		return errors.New("Missing delivery record for the existing session")
	}
	return nil
}

func requestFollowup(s, request, external object) {
	for _, k := range []string{"context_release", "report_evidence", "outcome", "outcome_prompted"} {
		delete(s, k)
	}
	touch(s)
	s["state"], s["actor"] = "waiting", "coordinator"
	s["lease_owner"], s["lease_expires_at"] = nil, nil
	if external != nil {
		s["worker"] = external
		s["summary"], s["next_action"] = "External review requested", "Import the independent report with review finish --file"
		request["outcome"], request["delivery"] = "prepared", "external"
	} else {
		s["summary"], s["next_action"] = "Follow-up saved in inbox", "Worker acknowledged inbox delivery"
		request["session_id"], request["outcome"], request["delivery"] = core.Obj(s["worker_session"])["session_id"], "pending", "inbox"
	}
	s["followup_request"] = request
}
func followupParent(parent string, ps object, dir string, r, s object, d display) error {
	children := core.Obj(ps["children"])
	if children == nil {
		children = object{}
	}
	children[core.Str(r["run_id"])] = snapshot(dir, r, s)
	reopened := ps["state"] == "completed"
	delete(ps, "context_release")
	touch(ps)
	ps["state"], ps["summary"], ps["next_action"], _ = project(children)
	ps["children"], ps["actor"] = children, "coordinator"
	if err := save(parent, ps); err != nil {
		return err
	}
	kind := "coordination.reconciled"
	if reopened {
		kind = "coordination.followup_reopened"
		if err := removeReport(parent); err != nil {
			return err
		}
	}
	if err := progress(parent, ps, d); err != nil {
		return err
	}
	request := core.Obj(s["followup_request"])
	return event(parent, kind, "", object{"child_run_dir": dir, "request_token": request["token"], "evidence": request["archive"], "revision": rev(ps)})
}
