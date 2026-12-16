package dispatch

import (
	"fmt"
	"path/filepath"
	"reflect"
	"time"

	"rkit/internal/run"
	"rkit/internal/shell"
)

func body(messages []object) []object {
	var rows []object
	for _, m := range messages {
		rows = append(rows, object{"id": m["id"], "kind": m["kind"], "body": m["body"], "created_at": m["created_at"]})
	}
	return rows
}

func (item observed) entry(now time.Time) object {
	s := item.status
	w, stall := obj(s["worker"]), obj(s["stalled"])
	state := str(s["state"])
	entry := object{"run_dir": item.dir, "worker": w["name"], "role": w["role"], "state": state, "summary": s["summary"]}
	if w["executor"] == "native" {
		entry["executor"], entry["worker"], entry["checkout"] = w["executor"], w["kind"], w["cwd"]
	}
	if item.Active {
		entry["quiet_minutes"] = nil
		if at, err := time.Parse(time.RFC3339Nano, str(s["heartbeat_at"])); err == nil {
			entry["quiet_minutes"] = max(0, int64(now.Sub(at)/time.Minute))
		}
	} else {
		outcome := ""
		if result := obj(s["outcome"]); state == "blocked" && result["key"] == run.OutcomeKey(s) {
			outcome = str(result["value"])
		}
		entry["outcome"], entry["next_action"] = outcome, s["next_action"]
		if path := filepath.Join(item.dir, "report.md"); regular(path) {
			entry["report"] = path
		}
	}
	if len(item.Messages) > 0 {
		entry["messages"] = body(item.Messages)
	}
	if len(item.Questions) > 0 {
		entry["unanswered"] = body(item.Questions)
	}
	if s["stalled"] != nil {
		entry["stalled"] = object{"kind": stall["kind"], "since": stall["since"]}
	}
	if item.More > 0 {
		entry["more_messages"] = item.More
	}
	if next := item.hints(entry["outcome"]); len(next) > 0 {
		entry["next"] = next
	}
	return entry
}

func parentNews(dir string) (object, object) {
	s, err := run.ReadStatus(dir)
	stall := obj(s["stalled"])
	if err != nil || s["stalled"] == nil || reflect.DeepEqual(obj(s["coordinator_seen"])["stalled"], stall["mark"]) {
		return nil, nil
	}
	exe, _ := quotedExe()
	action := "done"
	note := "every child has settled: accept what is still only reported, integrate, verify the parent's acceptance criteria, then"
	for _, child := range obj(s["children"]) {
		if has(str(obj(child)["state"]), "failed", "cancelled") {
			action = "cancel"
			note = "a child failed or was cancelled, so the parent cannot complete as it is: reopen or replace that child, or give the parent up"
			break
		}
	}
	next := fmt.Sprintf("%s: %s session %s %s '...' --expected-revision %s", note, fallback(exe, "rkit"), action, shell.Quote(dir), compact(s["revision"]))
	return object{"run_dir": dir, "role": "coordination", "state": s["state"], "summary": s["summary"], "next_action": s["next_action"], "stalled": object{"kind": stall["kind"], "since": stall["since"]}, "next": []string{next}}, object{"stalled": stall["mark"]}
}

func (item observed) hints(outcome any) []string {
	exe, _ := quotedExe()
	exe = fallback(exe, "rkit")
	dir := shell.Quote(item.dir)
	s := item.status
	w := obj(s["worker"])
	state, stall := str(s["state"]), str(obj(s["stalled"])["kind"])
	revision := compact(s["revision"])
	assignment := str(w["assignment_id"])
	if w["executor"] == "native" {
		if state != "blocked" {
			return nil
		}
		if truth(w["report_sha256"]) {
			return []string{str(s["next_action"])}
		}
		if truth(w["from_assignment"]) || truth(w["task_class"]) {
			return []string{"Inspect the checkout before repeating the original worker exec command, including --from or --task-class. Add --retry for a failed implementation."}
		}
		flag := ""
		if w["write"] == true {
			flag = " --retry"
		}
		return []string{fmt.Sprintf("Inspect the failure and checkout before retrying in a fresh copy: %s worker exec %s --role %s --kind %s%s", exe, dir, shell.Quote(str(w["role"])), shell.Quote(str(w["kind"])), flag)}
	}
	var next []string
	for _, q := range item.Questions {
		next = append(next, fmt.Sprintf("answer the question: %s inbox %s reply --message %s --key UNIQUE --body '...'", exe, dir, str(q["id"])))
	}
	if stall == "silent" {
		next = append(next, fmt.Sprintf("the worker has been quiet: read its pane with herdr agent read %s --source recent-unwrapped --lines 40, then answer what it waits on or cancel the session", str(w["name"])))
	}
	dispatch := fmt.Sprintf("%s worker start %s --role %s", exe, dir, fallback(w["role"], "ROLE"))
	follow := fmt.Sprintf("%s worker follow-up %s --brief '...' --expected-revision %s --expected-assignment %s --wake", exe, dir, revision, assignment)
	finish := func(action string) string {
		return fmt.Sprintf("%s session %s %s '...' --expected-revision %s", exe, action, dir, revision)
	}
	cancel := "or give it up: " + finish("cancel")
	switch {
	case state == "queued" && assignment == "":
		next = append(next, "not started yet: "+dispatch, cancel)
	case state == "blocked" && unread(w):
		next = append(next, "the assignment never reached the worker: run the same dispatch again: "+dispatch, cancel)
	case stall == "unbound":
		next = append(next, "the assignment has not reached a worker: run the same dispatch again: "+dispatch)
	case state == "blocked" && assignment == "":
		next = append(next, "No worker assigned. Follow next_action.", cancel)
	case state == "blocked" && outcome == "done":
		next = append(next, "check report.md against the acceptance criteria in run.json, then accept it: "+finish("done"), "or send more work to the same worker: "+follow)
	case state == "blocked":
		next = append(next, "read report.md and progress.md, decide, then continue with the same worker: "+follow, cancel)
	case run.Terminal(state):
		next = append(next, fmt.Sprintf("when you need nothing more from this worker: %s worker close %s --reason '...'", exe, dir))
	}
	return next
}
