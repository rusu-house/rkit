package run

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"strings"
)

func fired(component, rule, target, mode string) error {
	return core.AppendEvent(core.StateRoot(), "component.fired", "hook", obj{"component": component, "rule": rule, "target": core.Sanitize(target, 120), "mode": mode}, 0600)
}
func OutcomeKey(s obj) string {
	request := object(s["followup_request"])
	token := ""
	if request["outcome"] == "received" {
		token = str(request["token"])
	}
	return fmt.Sprintf("%d:%s:%s", attempt(s), str(object(s["worker"])["assignment_id"]), token)
}
func (h workerHook) stop() int {
	guard, err := lock(h.dir)
	if err != nil {
		return 0
	}
	s, err := status(h.dir)
	if err != nil || h.checked(s) != nil {
		guard.Close()
		return 0
	}
	result, err := h.recordStop(s)
	guard.Close()
	if err != nil {
		return 0
	}
	if result.changed && ReconcileParent(h.dir) != nil {
		return 0
	}
	if result.added {
		NotifyInbox()
	}
	if result.rejected {
		return 2
	}
	return 0
}

type stopResult struct{ added, changed, rejected bool }

func (h workerHook) recordStop(s obj) (stopResult, error) {
	var result stopResult
	dir := h.dir
	report := strings.TrimSpace(str(h.data["last_assistant_message"]))
	path := filepath.Join(dir, "report.md")
	if s["state"] == "completed" && regular(path) {
		if evidence := filepath.Join(dir, str(s["report_evidence"])); regular(evidence) {
			path = evidence
		}
		result.added = reportNotice(dir, s, path)
		return result, nil
	}
	if report != "" {
		if err := replaceReport(dir, "# Worker report\n\n"+core.Sanitize(report, 50000)+"\n"); err != nil {
			return result, err
		}
	}
	if Terminal(s["state"]) {
		if report != "" {
			evidence := evidencePath(dir, s, report)
			if err := save(dir, s); err != nil {
				return result, err
			}
			result.added = reportNotice(dir, s, evidence)
		}
		return result, nil
	}
	return h.finishWork(s, report, path)
}

func (h workerHook) finishWork(s obj, report, path string) (stopResult, error) {
	var stop stopResult
	blocked := s["state"] == "blocked"
	settled := blocked && regular(path) && s["lease_owner"] != h.actor
	contract := h.role != "ci-manager"
	stated := result{value: "unstated"}
	if contract {
		stated = readResult(report)
	}
	key := OutcomeKey(s)
	early := contract && report != "" && stated.value == "unstated" && s["state"] == "running"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(report))))
	last := object(s["stop_continued"])
	repeated := last["key"] == key && last["report"] == digest
	if n := continued(s, key); early && n < continueLimit && !repeated {
		s["stop_continued"] = obj{"key": key, "count": n + 1, "report": digest}
		s["outcome_prompted"] = key
		fired("worker-stop", "early-stop", filepath.Base(h.dir), "on")
		if err := save(h.dir, s); err != nil {
			return stop, err
		}
		r, _ := readRun(h.dir)
		fmt.Fprintln(os.Stderr, continuation(n+1, paths(r["acceptance_criteria"])))
		return stopResult{rejected: true}, nil
	}
	_, hasEvidence := s["report_evidence"]
	unreported := report == "" && (!regular(path) || object(s["followup_request"])["outcome"] == "received" && !hasEvidence)
	malformed := !unreported && !early && contract && report != "" && !stated.complete() && s["outcome_prompted"] != key
	if (unreported || malformed) && !truth(h.data["stop_hook_active"]) && number(s["stop_rejected"], -1) != rev(s) {
		rule, message := "no-report", "止まる前に最終報告を送る。"
		if malformed {
			rule, message = "report-format", stated.prompt()
			s["outcome_prompted"] = key
		} else if contract {
			message += " " + reportFormat
		}
		fired("worker-stop", rule, filepath.Base(h.dir), "on")
		s["stop_rejected"] = rev(s)
		if err := save(h.dir, s); err != nil {
			return stop, err
		}
		fmt.Fprintln(os.Stderr, message)
		return stopResult{rejected: true}, nil
	}
	delete(s, "stop_rejected")
	if unreported {
		if err := replaceReport(h.dir, "# Worker report\n\nThe worker attempted to stop without a final report.\n"); err != nil {
			return stop, err
		}
		s["report_evidence"] = "report.md"
	}
	evidence := evidencePath(h.dir, s, report)
	previous := object(s["outcome"])
	restated := previous["key"] == key && previous["value"] != "unstated"
	record := contract && (!blocked || report != "")
	keep := blocked && (!record || stated.value == "unstated" && !restated)
	if record {
		s["outcome"] = obj{"value": stated.value, "complete": stated.complete(), "key": key, "fields": stated.fields}
	}
	if settled && keep {
		if err := save(h.dir, s); err != nil {
			return stop, err
		}
		stop.added = report != "" && reportNotice(h.dir, s, evidence)
		return stop, nil
	}
	if err := h.handoff(s, stated, keep, report != ""); err != nil {
		return stop, err
	}
	return stopResult{changed: true, added: reportNotice(h.dir, s, evidence)}, nil
}

func (h workerHook) handoff(s obj, stated result, keep, reported bool) error {
	r, err := readRun(h.dir)
	if err != nil {
		return err
	}
	diagnosis := reported && object(s["worker"])["role"] == "ci-manager" && object(r["trigger"])["native_watch"] == true
	summary, action := stated.handoff()
	if keep {
		summary, action = str(s["summary"]), str(s["next_action"])
	} else if diagnosis {
		summary, action = "CI failure diagnosis returned to coordinator", "Read report.md and choose a retry or an implementation worker for the fix"
	}
	d := display{done: []string{}, evidence: []string{"Stop hook persisted report.md before releasing the worker."}, decision: "Coordinator classifies the remaining work from durable evidence."}
	switch {
	case !keep && stated.value == "done":
		d.decision = "Coordinator accepts the report or sends a follow-up."
		d.blockers = []string{}
	case diagnosis:
		d.blockers = []string{"A failed CI check needs coordinator action."}
	case keep || stated.value == "unstated":
		d.blockers = []string{"No deterministic terminal oracle completed this run."}
	default:
		d.blockers = []string{summary}
	}
	outcome := object(s["outcome"])
	if outcome["key"] != OutcomeKey(s) {
		outcome = nil
	}
	o := options{"--state": {"blocked"}, "--actor": {h.actor}, "--summary": {summary}, "--next-action": {action}}
	if err := transition(h.dir, r, s, o, nil, outcome); err != nil {
		return err
	}
	return progress(h.dir, s, d)
}
