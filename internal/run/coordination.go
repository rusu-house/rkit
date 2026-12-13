package run

import (
	"ai-harness/internal/core"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func checkParent(dir, m, parent string, allowTerminal bool) (obj, error) {
	if m != "execution" {
		return nil, errors.New("only execution sessions may have a parent")
	}
	child := Resolve(core.ExpandHome(dir))
	if child == parent {
		return nil, errors.New("a session cannot be its own parent")
	}
	if filepath.Dir(child) != filepath.Dir(parent) {
		return nil, errors.New("parent and child sessions must be siblings in the same repository ledger")
	}
	r, err := readRun(parent)
	if err != nil {
		return nil, err
	}
	if mode(r) != "coordination" {
		return nil, errors.New("parent session must be a coordination session")
	}
	if truth(r["parent_run_dir"]) {
		return nil, errors.New("nested coordination sessions are not supported")
	}
	s, err := status(parent)
	if err != nil {
		return nil, err
	}
	if Terminal(s["state"]) && !allowTerminal {
		return nil, errors.New("cannot add a child to a terminal coordination session")
	}
	return r, nil
}
func ParentDir(dir string, r obj) (string, error) {
	path := str(r["parent_run_dir"])
	if path == "" {
		return "", nil
	}
	path = Resolve(core.ExpandHome(path))
	_, err := checkParent(dir, mode(r), path, true)
	return path, err
}
func siblings(dir string) []string {
	var found []string
	for _, p := range dirs(filepath.Dir(filepath.Clean(dir))) {
		if p != filepath.Clean(dir) && regular(filepath.Join(p, "run.json")) {
			found = append(found, p)
		}
	}
	return found
}
func snapshot(dir string, r, s obj) obj {
	w, request, result := object(s["worker"]), object(s["followup_request"]), object(s["outcome"])
	token, outcome := "", ""
	if request["outcome"] == "received" {
		token = str(request["token"])
	}
	if s["state"] == "blocked" && result["key"] == fmt.Sprintf("%d:%s:%s", attempt(s), str(w["assignment_id"]), token) {
		outcome = str(result["value"])
	}
	return obj{"run_id": r["run_id"], "run_dir": Resolve(dir), "kind": r["kind"], "state": s["state"], "summary": clean(str(s["summary"])), "next_action": clean(str(s["next_action"])), "active_pane_id": nullable(w["pane_id"]), "worker_name": nullable(w["name"]), "assignment_id": nullable(w["assignment_id"]), "attempt": attempt(s), "revision": rev(s), "updated_at": s["updated_at"], "outcome": outcome}
}

func project(children obj) (state, summary, action string, d display) {
	counts := map[string]int{}
	d.done = []string{}
	d.blockers = []string{}
	for _, id := range sorted(children) {
		c := object(children[id])
		st, ok := c["state"].(string)
		if !ok {
			st = "unknown"
		}
		if st == "blocked" && c["outcome"] == "done" {
			st = "reported"
		}
		counts[st]++
		if st == "blocked" || st == "failed" || st == "cancelled" {
			d.blockers = append(d.blockers, fmt.Sprintf("%s: %s — %s", id, st, str(c["summary"])))
		}
		if st == "completed" {
			d.done = append(d.done, id+" completed")
		}
		pane, ok := c["active_pane_id"].(string)
		if !ok {
			pane = "none"
		}
		d.evidence = append(d.evidence, fmt.Sprintf("%s: state=%s, attempt=%v, pane=%s, revision=%v", id, str(c["state"]), c["attempt"], pane, c["revision"]))
	}
	parts := []string{}
	for _, name := range sorted(counts) {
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
	r, err := readRun(dir)
	if err != nil {
		return err
	}
	s, err := status(dir)
	if err != nil {
		return err
	}
	parent, err := ParentDir(dir, r)
	if err != nil || parent == "" {
		return err
	}
	child, id := snapshot(dir, r, s), str(r["run_id"])
	guard, err := lock(parent)
	if err != nil {
		return err
	}
	defer guard.Close()
	p, err := readRun(parent)
	if err != nil {
		return err
	}
	if mode(p) != "coordination" {
		return errors.New("parent session must remain a coordination session")
	}
	ps, err := status(parent)
	if err != nil {
		return err
	}
	children := object(ps["children"])
	if children == nil {
		children = obj{}
	}
	old, exists := children[id]
	if exists {
		if object(old)["run_dir"] != child["run_dir"] {
			return fmt.Errorf("child run_id already registered from %s", str(object(old)["run_dir"]))
		}
		if number(object(old)["revision"], -1) > rev(child) {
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
	if err := event(parent, "coordination.reconciled", "hook:coordination", obj{"state": state, "child_run_id": id, "child_state": child["state"], "child_pane_id": child["active_pane_id"], "revision": rev(ps)}); err != nil {
		return err
	}
	return progress(parent, ps, d)
}
func Reconcile(dir string) (obj, error) {
	r, err := readRun(dir)
	if err != nil {
		return nil, err
	}
	if mode(r) == "execution" {
		if err := ReconcileParent(dir); err != nil {
			return nil, err
		}
	} else {
		for _, child := range siblings(dir) {
			if c, e := readRun(child); e == nil && str(c["parent_run_dir"]) != "" && Resolve(str(c["parent_run_dir"])) == Resolve(dir) {
				_ = ReconcileParent(child)
			}
		}
	}
	return status(dir)
}

// Check the ledger as well as the cached projection, which can lag a crash.
func terminalChildren(dir string, s obj, target string, sweeping bool) (obj, error) {
	listed := object(s["children"])
	disk := map[string]string{}
	fresh := obj{}
	skipped := []string{}
	const unreadable = "Cannot complete coordination. Child %s has unreadable run.json: %v"
	for _, path := range siblings(dir) {
		r, err := readRun(path)
		if err != nil {
			for _, id := range sorted(listed) {
				if at := str(object(listed[id])["run_dir"]); at != "" && Resolve(at) == Resolve(path) {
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
		if p := str(r["parent_run_dir"]); p != "" && Resolve(p) == Resolve(dir) {
			disk[str(r["run_id"])] = Resolve(path)
		}
	}
	for _, id := range sorted(listed) {
		if _, ok := fresh[id]; ok || disk[id] != "" {
			continue
		}
		at := str(object(listed[id])["run_dir"])
		_, err := readRun(at)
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
	for _, id := range sorted(disk) {
		path := disk[id]
		if truth(listed[id]) && Resolve(str(object(listed[id])["run_dir"])) != path {
			return nil, fmt.Errorf("Child %s path differs from the parent's children list", id)
		}
		child, err := status(path)
		if err != nil {
			return nil, err
		}
		if target == "completed" && child["state"] != "completed" {
			return nil, fmt.Errorf("Child %s has not completed", id)
		}
		r, err := readRun(path)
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
