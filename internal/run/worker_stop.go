package run

import (
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"strings"
)

func OutcomeKey(s object) string {
	request := core.Obj(s["followup_request"])
	token := ""
	if request["outcome"] == "received" {
		token = core.Str(request["token"])
	}
	return fmt.Sprintf("%d:%s:%s", attempt(s), core.Str(core.Obj(s["worker"])["assignment_id"]), token)
}
func (h workerHook) stop() int {
	guard, err := lock(h.dir)
	if err != nil {
		return 0
	}
	s, err := Status(h.dir)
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

func (h workerHook) recordStop(s object) (stopResult, error) {
	var result stopResult
	dir := h.dir
	report := strings.TrimSpace(core.Str(h.data["last_assistant_message"]))
	path := filepath.Join(dir, "report.md")
	if s["state"] == "completed" && core.IsFile(path) {
		if evidence := filepath.Join(dir, core.Str(s["report_evidence"])); core.IsFile(evidence) {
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

func (h workerHook) finishWork(s object, report, path string) (stopResult, error) {
	settled := s["state"] == "blocked" && core.IsFile(path) && s["lease_owner"] != h.actor
	contract := h.role != "ci-manager"
	stated := result{value: "unstated"}
	if contract {
		stated = readResult(report)
	}
	key := OutcomeKey(s)
	early := contract && report != "" && stated.value == "unstated" && s["state"] == "running"
	if early {
		if rejected, err := h.continueWork(s, key, report); rejected || err != nil {
			return stopResult{rejected: rejected}, err
		}
	}
	_, hasEvidence := s["report_evidence"]
	unreported := report == "" && (!core.IsFile(path) || core.Obj(s["followup_request"])["outcome"] == "received" && !hasEvidence)
	malformed := !early && contract && report != "" && !stated.complete() && s["outcome_prompted"] != key
	retried := core.Truth(h.data["stop_hook_active"]) || core.Int(s["stop_rejected"], -1) == rev(s)
	switch {
	case malformed && !retried:
		s["outcome_prompted"] = key
		return h.rejectStop(s, "report-format", stated.prompt())
	case unreported && !retried:
		return h.rejectStop(s, "no-report", h.reportRequest())
	}
	delete(s, "stop_rejected")
	if unreported {
		if err := replaceReport(h.dir, "# Worker report\n\nThe worker attempted to stop without a final report.\n"); err != nil {
			return stopResult{}, err
		}
		s["report_evidence"] = "report.md"
	}
	evidence := evidencePath(h.dir, s, report)
	keep := h.recordOutcome(s, stated, report != "")
	if settled && keep {
		if err := save(h.dir, s); err != nil {
			return stopResult{}, err
		}
		return stopResult{added: report != "" && reportNotice(h.dir, s, evidence)}, nil
	}
	if err := h.handoff(s, stated, keep, report != ""); err != nil {
		return stopResult{}, err
	}
	return stopResult{changed: true, added: reportNotice(h.dir, s, evidence)}, nil
}

// continueWork sends a worker back when its message ended the turn without a
// result. The same message twice, or too many of them, is accepted as a stop.
func (h workerHook) continueWork(s object, key, report string) (bool, error) {
	digest := core.Digest(strings.TrimSpace(report))
	last := core.Obj(s["stop_continued"])
	n := continued(s, key)
	if n >= continueLimit || last["key"] == key && last["report"] == digest {
		return false, nil
	}
	s["stop_continued"] = object{"key": key, "count": n + 1, "report": digest}
	s["outcome_prompted"] = key
	core.ComponentFired("worker-stop", "early-stop", filepath.Base(h.dir), "on")
	if err := save(h.dir, s); err != nil {
		return false, err
	}
	r, _ := Spec(h.dir)
	fmt.Fprintln(os.Stderr, continuation(n+1, paths(r["acceptance_criteria"])))
	return true, nil
}

func (h workerHook) reportRequest() string {
	message := "止まる前に最終報告を送る。"
	if h.role == "ci-manager" {
		return message
	}
	return message + " " + reportFormat
}

func (h workerHook) rejectStop(s object, rule, message string) (stopResult, error) {
	core.ComponentFired("worker-stop", rule, filepath.Base(h.dir), "on")
	s["stop_rejected"] = rev(s)
	if err := save(h.dir, s); err != nil {
		return stopResult{}, err
	}
	fmt.Fprintln(os.Stderr, message)
	return stopResult{rejected: true}, nil
}

// recordOutcome reports whether an earlier blocked state should stay as it is.
func (h workerHook) recordOutcome(s object, stated result, reported bool) bool {
	key, previous := OutcomeKey(s), core.Obj(s["outcome"])
	restated := previous["key"] == key && previous["value"] != "unstated"
	blocked := s["state"] == "blocked"
	record := h.role != "ci-manager" && (!blocked || reported)
	if record {
		s["outcome"] = object{"value": stated.value, "complete": stated.complete(), "key": key, "fields": stated.fields}
	}
	return blocked && (!record || stated.value == "unstated" && !restated)
}

func (h workerHook) handoff(s object, stated result, keep, reported bool) error {
	r, err := Spec(h.dir)
	if err != nil {
		return err
	}
	diagnosis := reported && core.Obj(s["worker"])["role"] == "ci-manager"
	summary, action := stated.handoff()
	if keep {
		summary, action = core.Str(s["summary"]), core.Str(s["next_action"])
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
	outcome := core.Obj(s["outcome"])
	if outcome["key"] != OutcomeKey(s) {
		outcome = nil
	}
	o := options{"--state": {"blocked"}, "--actor": {h.actor}, "--summary": {summary}, "--next-action": {action}}
	if err := transition(h.dir, r, s, o, nil, outcome); err != nil {
		return err
	}
	return progress(h.dir, s, d)
}
