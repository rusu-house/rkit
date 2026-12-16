package run

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"strings"
)

func checkParent(dir, m, parent string, allowTerminal bool) (object, error) {
	if m != "execution" {
		return nil, errors.New("only execution sessions may have a parent")
	}
	child := core.RealPath(core.ExpandHome(dir))
	if child == parent {
		return nil, errors.New("a session cannot be its own parent")
	}
	if filepath.Dir(child) != filepath.Dir(parent) {
		return nil, errors.New("parent and child sessions must be siblings in the same repository ledger")
	}
	r, err := Spec(parent)
	if err != nil {
		return nil, err
	}
	if mode(r) != "coordination" {
		return nil, errors.New("parent session must be a coordination session")
	}
	if core.Truth(r["parent_run_dir"]) {
		return nil, errors.New("nested coordination sessions are not supported")
	}
	s, err := Status(parent)
	if err != nil {
		return nil, err
	}
	if Terminal(s["state"]) && !allowTerminal {
		return nil, errors.New("cannot add a child to a terminal coordination session")
	}
	return r, nil
}
func ParentDir(dir string, r object) (string, error) {
	path := core.Str(r["parent_run_dir"])
	if path == "" {
		return "", nil
	}
	path = core.RealPath(core.ExpandHome(path))
	_, err := checkParent(dir, mode(r), path, true)
	return path, err
}
func siblings(dir string) []string {
	var found []string
	for _, p := range dirs(filepath.Dir(filepath.Clean(dir))) {
		if p != filepath.Clean(dir) && core.IsFile(filepath.Join(p, "run.json")) {
			found = append(found, p)
		}
	}
	return found
}
func snapshot(dir string, r, s object) object {
	w, request, result := core.Obj(s["worker"]), core.Obj(s["followup_request"]), core.Obj(s["outcome"])
	token, outcome := "", ""
	if request["outcome"] == "received" {
		token = core.Str(request["token"])
	}
	if s["state"] == "blocked" && result["key"] == fmt.Sprintf("%d:%s:%s", attempt(s), core.Str(w["assignment_id"]), token) {
		outcome = core.Str(result["value"])
	}
	return object{"run_id": r["run_id"], "run_dir": core.RealPath(dir), "kind": r["kind"], "state": s["state"], "summary": clean(core.Str(s["summary"])), "next_action": clean(core.Str(s["next_action"])), "active_pane_id": nullable(w["pane_id"]), "worker_name": nullable(w["name"]), "assignment_id": nullable(w["assignment_id"]), "attempt": attempt(s), "revision": rev(s), "updated_at": s["updated_at"], "outcome": outcome}
}

func project(children object) (state, summary, action string, d display) {
	counts := map[string]int{}
	d.done = []string{}
	d.blockers = []string{}
	for _, id := range core.SortedKeys(children) {
		c := core.Obj(children[id])
		st, ok := c["state"].(string)
		if !ok {
			st = "unknown"
		}
		if st == "blocked" && c["outcome"] == "done" {
			st = "reported"
		}
		counts[st]++
		if st == "blocked" || st == "failed" || st == "cancelled" {
			d.blockers = append(d.blockers, fmt.Sprintf("%s: %s — %s", id, st, core.Str(c["summary"])))
		}
		if st == "completed" {
			d.done = append(d.done, id+" completed")
		}
		pane, ok := c["active_pane_id"].(string)
		if !ok {
			pane = "none"
		}
		d.evidence = append(d.evidence, fmt.Sprintf("%s: state=%s, attempt=%v, pane=%s, revision=%v", id, core.Str(c["state"]), c["attempt"], pane, c["revision"]))
	}
	parts := []string{}
	for _, name := range core.SortedKeys(counts) {
		parts = append(parts, fmt.Sprintf("%s=%d", name, counts[name]))
	}
	summary = strings.Join(parts, ", ")
	if summary == "" {
		summary = "no child runs registered"
	}
	switch n := len(children); {
	case len(d.blockers) > 0:
		state, action, d.decision = "blocked", "coordinator reviews blocked child evidence and decides retry, reroute, or escalation", "Resolve the blocked or failed child runs before integration."
	case n > 0 && counts["completed"] == n:
		state, action, d.decision = "waiting", "coordinator integrates child reports and verifies the parent acceptance criteria", "Coordinator must run the integration oracle before marking the parent completed."
	case n > 0 && counts["completed"]+counts["reported"] == n:
		state, action, d.decision = "waiting", "coordinator checks each reported child against its acceptance criteria, marks it completed, then integrates", "Every child has reported. Accept or follow up each report before integration."
	case counts["queued"] != n:
		state, action = "running", "monitor active children and start any queued child runs"
	default:
		state, action = "queued", "coordinator creates or starts independent child execution runs"
	}
	return
}

func ReconcileParent(dir string) error {
	r, err := Spec(dir)
	if err != nil {
		return err
	}
	s, err := Status(dir)
	if err != nil {
		return err
	}
	parent, err := ParentDir(dir, r)
	if err != nil || parent == "" {
		return err
	}
	child, id := snapshot(dir, r, s), core.Str(r["run_id"])
	guard, err := lock(parent)
	if err != nil {
		return err
	}
	defer guard.Close()
	p, err := Spec(parent)
	if err != nil {
		return err
	}
	if mode(p) != "coordination" {
		return errors.New("parent session must remain a coordination session")
	}
	ps, err := Status(parent)
	if err != nil {
		return err
	}
	children := core.Obj(ps["children"])
	if children == nil {
		children = object{}
	}
	old, exists := children[id]
	if exists {
		if core.Obj(old)["run_dir"] != child["run_dir"] {
			return fmt.Errorf("child run_id already registered from %s", core.Str(core.Obj(old)["run_dir"]))
		}
		if core.Int(core.Obj(old)["revision"], -1) > rev(child) {
			return nil
		}
	}
	if Terminal(ps["state"]) {
		return nil
	}
	children[id] = child
	state, summary, action, d := project(children)
	before, _ := core.EncodeJSON(old, false)
	after, _ := core.EncodeJSON(child, false)
	if bytes.Equal(before, after) && ps["state"] == state && ps["summary"] == summary && ps["next_action"] == action {
		return nil
	}
	touch(ps)
	ps["actor"], ps["children"], ps["heartbeat_at"] = "hook:coordination", children, ps["updated_at"]
	ps["state"], ps["summary"], ps["next_action"] = state, summary, action
	if err := save(parent, ps); err != nil {
		return err
	}
	if err := event(parent, "coordination.reconciled", "hook:coordination", object{"state": state, "child_run_id": id, "child_state": child["state"], "child_pane_id": child["active_pane_id"], "revision": rev(ps)}); err != nil {
		return err
	}
	return progress(parent, ps, d)
}
func Reconcile(dir string) (object, error) {
	r, err := Spec(dir)
	if err != nil {
		return nil, err
	}
	if mode(r) == "execution" {
		if err := ReconcileParent(dir); err != nil {
			return nil, err
		}
	} else {
		for _, child := range siblings(dir) {
			if c, e := Spec(child); e == nil && core.Str(c["parent_run_dir"]) != "" && core.RealPath(core.Str(c["parent_run_dir"])) == core.RealPath(dir) {
				_ = ReconcileParent(child)
			}
		}
	}
	return Status(dir)
}

// Check the ledger as well as the cached projection, which can lag a crash.
func terminalChildren(dir string, s object, target string, sweeping bool) (object, error) {
	listed := core.Obj(s["children"])
	disk := map[string]string{}
	fresh := object{}
	skipped := []string{}
	const unreadable = "Cannot complete coordination. Child %s has unreadable run.json: %v"
	for _, path := range siblings(dir) {
		r, err := Spec(path)
		if err != nil {
			for _, id := range core.SortedKeys(listed) {
				if at := core.Str(core.Obj(listed[id])["run_dir"]); at != "" && core.RealPath(at) == core.RealPath(path) {
					if target == "completed" {
						return nil, fmt.Errorf(unreadable, id, err)
					}
					fresh[id] = listed[id]
					break
				}
			}
			if target == "completed" {
				return nil, fmt.Errorf("Cannot complete coordination. Cannot verify child membership: %v", err)
			}
			if !sweeping {
				skipped = append(skipped, "Skipping unreadable child candidate: "+err.Error())
			}
			continue
		}
		if p := core.Str(r["parent_run_dir"]); p != "" && core.RealPath(p) == core.RealPath(dir) {
			disk[core.Str(r["run_id"])] = core.RealPath(path)
		}
	}
	for _, id := range core.SortedKeys(listed) {
		if _, ok := fresh[id]; ok || disk[id] != "" {
			continue
		}
		at := core.Str(core.Obj(listed[id])["run_dir"])
		_, err := Spec(at)
		if err != nil {
			if target == "completed" {
				return nil, fmt.Errorf(unreadable, id, err)
			}
			skipped = append(skipped, "Skipping unreadable child candidate: "+err.Error())
		} else {
			path := filepath.Join(at, "run.json")
			if target == "completed" {
				return nil, fmt.Errorf("Cannot complete coordination. Child %s no longer matches the parent record: %s", id, path)
			}
			skipped = append(skipped, "Skipping record that no longer belongs to this parent: "+path)
		}
		fresh[id] = listed[id]
	}
	for _, id := range core.SortedKeys(disk) {
		path := disk[id]
		if core.Truth(listed[id]) && core.RealPath(core.Str(core.Obj(listed[id])["run_dir"])) != path {
			return nil, fmt.Errorf("Child %s path differs from the parent's children list", id)
		}
		child, err := Status(path)
		if err != nil {
			return nil, err
		}
		if target == "completed" && child["state"] != "completed" {
			return nil, fmt.Errorf("Child %s has not completed", id)
		}
		r, err := Spec(path)
		if err != nil {
			return nil, err
		}
		fresh[id] = snapshot(path, r, child)
	}
	if target == "completed" && len(fresh) == 0 {
		return nil, errors.New("Cannot complete coordination without child sessions")
	}
	for _, message := range skipped {
		fmt.Fprintln(os.Stderr, "session:", message)
	}
	return fresh, nil
}
