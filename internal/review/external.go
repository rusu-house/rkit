package review

import (
	"errors"
	"path/filepath"
	"rkit/internal/args"
	"rkit/internal/core"
	"rkit/internal/run"
	"strings"
	"unicode/utf8"
)

// The caller selects and authenticates the independent process. A per-request
// header prevents accidental reuse across commits, rounds and reviewer slots.
func externalWorker(dir, checkout, head string, route object) (object, error) {
	id, err := core.UUID()
	if err != nil {
		return nil, err
	}
	return object{"external": true, "private_review_copy": true, "cwd": checkout, "head": head,
		"assignment_id": id, "kind": route["kind"], "model": route["model"], "effort": route["effort"], "role": "reviewer",
		"report_header": "Review " + filepath.Base(dir) + " " + head + " " + id}, nil
}

func externalInfo(w object, brief string) object {
	return object{"checkout": w["cwd"], "brief": brief, "report_header": w["report_header"],
		"kind": w["kind"], "model": w["model"], "effort": w["effort"]}
}

func externalAssignment(dir, checkout, head, brief string, route object) (object, error) {
	w, err := externalWorker(dir, checkout, head, route)
	if err != nil {
		return nil, err
	}
	data, err := core.EncodeJSON(w, false)
	if err != nil {
		return nil, err
	}
	_, err = run.Update(dir, map[string][]string{"--state": {"waiting"}, "--actor": {"coordinator"}, "--summary": {"External review requested"}, "--next-action": {"Import the independent report with review finish --file"}, "--worker-json": {string(data)}})
	if err != nil {
		return nil, err
	}
	return externalInfo(w, brief), nil
}

func (r reviewRun) importExternal(a args.Args) error {
	s := read(r.dir, "status.json")
	w := core.Obj(s["worker"])
	if !a.Has("--file") || s["state"] != "waiting" || w["external"] != true || core.Str(w["report_header"]) == "" {
		return refuse("Use --file with a pending external review")
	}
	text, err := core.ReadText(a.Get("--file"))
	if err != nil {
		return err
	}
	return r.acceptReport(w, text)
}

func (r reviewRun) acceptReport(w object, text string) error {
	header, body, ok := strings.Cut(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if !ok || header != w["report_header"] {
		return refuse("Use the exact report_header from the current review request as the first line")
	}
	if utf8.RuneCountInString(text) > 50000 {
		return errors.New("Review report exceeds 50000 characters")
	}
	body = core.Sanitize(body, 50000)
	verdict, _, _ := strings.Cut(body, "\n")
	if !verdictLine.MatchString(verdict) || !targetLine.MatchString(verdict) {
		return refuse("The line immediately after report_header must give the verdict and target commit")
	}
	report := parseReport(body, core.Str(w["kind"]), len(rounds(r.dir))+1)
	head := core.Str(w["head"])
	if report.Verdict == "" || len(report.Target) < 7 || !strings.HasPrefix(head, report.Target) || !core.IsFullObjectID(head) {
		return refuse("Include a verdict and the target commit, e.g. 判定: 合格 — 対象 %s", core.Clip(head, 12))
	}
	if report.Verdict == needsFix && !r.actionable(report) {
		return refuse("Include the findings in the requested format before importing a change request")
	}
	if gitValue(core.Str(w["cwd"]), "rev-parse", "HEAD") != head {
		return refuse("External checkout HEAD differs from the review request")
	}
	if edits, err := core.GitOutput(core.Str(w["cwd"]), "status", "--porcelain", "--untracked-files=no", "--ignore-submodules=none"); err != nil || len(edits) > 0 {
		return refuse("Review checkout has tracked edits or cannot be verified")
	}
	return core.AtomicText(filepath.Join(r.dir, "report.md"), []byte("# "+header+"\n\n"+body+"\n"))
}

// Read only. Reprinting a request must not invalidate an answer in flight.
func (r reviewRun) pending(retry bool) error {
	if r.trigger["external"] != true {
		return refuse("Expected a review started with --external")
	}
	entries := []object{}
	for _, slot := range r.reviewers() {
		status := read(slot.dir, "status.json")
		if status["state"] == "completed" {
			continue
		}
		w := core.Obj(status["worker"])
		if status["state"] != "waiting" || w["external"] != true || core.Str(w["report_header"]) == "" {
			entries = append(entries, object{"run_id": slot.RunID, "run_dir": slot.dir, "error": "Incomplete assignment. Inspect the session before starting a new review"})
			continue
		}
		brief := "run.json"
		if core.Obj(status["followup_request"])["delivery"] == "external" {
			brief = "artifacts/re-review.md"
		}
		item := externalInfo(w, filepath.Join(slot.dir, brief))
		item["run_dir"], item["head"] = slot.dir, w["head"]
		entries = append(entries, item)
	}
	var err error
	if retry {
		if r.trigger["native"] != true {
			return refuse("Retry requires a review started with --native")
		}
		if len(entries) == 0 {
			return refuse("No pending reviewers")
		}
		err = runReviewers(entries)
	}
	core.PrintJSON(object{"review_run": r.dir, "reviewers": entries}, true)
	return err
}

// An optional suggestion cannot account for a request for changes. On a
// follow-up an explicitly open, previously recorded blocker also qualifies.
func (r reviewRun) actionable(report report) bool {
	for _, f := range report.Findings {
		if f.Severity == must {
			return true
		}
	}
	if len(report.Closures) == 0 {
		return false
	}
	ledger := load(core.Str(r.spec["parent_run_dir"])).build()
	for _, rv := range ledger.Reviewers {
		if rv.dir != r.dir {
			continue
		}
		for _, c := range report.Closures {
			if c.Status != open {
				continue
			}
			for _, f := range ledger.Findings {
				if f.Severity == must && f.Reviewer == rv.ID && (c.ID == f.ID || c.ID == strings.TrimPrefix(f.ID, rv.ID+"-")) {
					return true
				}
			}
		}
	}
	return false
}
