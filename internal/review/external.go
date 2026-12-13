package review

import (
	"ai-harness/internal/args"
	"ai-harness/internal/core"
	"ai-harness/internal/run"
	"errors"
	"path/filepath"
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
	w := obj(s["worker"])
	if !a.Has("--file") || s["state"] != "waiting" || w["external"] != true || str(w["report_header"]) == "" {
		return refuse("Use --file with a pending external review")
	}
	text, err := readText(a.Get("--file"))
	if err != nil {
		return err
	}
	header, body, ok := strings.Cut(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if !ok || header != w["report_header"] {
		return refuse("Use the exact report_header from the current review request as the first line")
	}
	if utf8.RuneCountInString(text) > 50000 {
		return errors.New("Review report exceeds 50000 characters")
	}
	body = core.Sanitize(body, 50000)
	report := parseReport(body, str(w["kind"]), 1)
	head := str(w["head"])
	if report.Verdict == "" || len(report.Target) < 7 || !strings.HasPrefix(head, report.Target) || !fullSHA.MatchString(head) {
		return refuse("Include a verdict and the target commit, e.g. 判定: 合格 — 対象 %s", clip(head, 12))
	}
	if report.Verdict == "要修正" && len(report.Findings) == 0 && len(report.Closures) == 0 {
		return refuse("Include the findings in the requested format before importing a change request")
	}
	if value(str(w["cwd"]), "rev-parse", "HEAD") != head {
		return refuse("External checkout HEAD differs from the review request")
	}
	if _, err := git(str(w["cwd"]), "diff", "--quiet", "--no-ext-diff", "--ignore-submodules=none", "HEAD", "--"); err != nil {
		return refuse("Review checkout has tracked edits or cannot be verified")
	}
	return core.AtomicText(filepath.Join(r.dir, "report.md"), []byte("# "+header+"\n\n"+body+"\n"))
}

// Read only. Reprinting a request must not invalidate an answer in flight.
func (r reviewRun) pending() error {
	if r.trigger["external"] != true {
		return refuse("Expected a review started with --external")
	}
	entries := []object{}
	for _, slot := range r.reviewers() {
		status := read(slot.dir, "status.json")
		if status["state"] == "completed" {
			continue
		}
		w := obj(status["worker"])
		if status["state"] != "waiting" || w["external"] != true || str(w["report_header"]) == "" {
			return refuse("Incomplete assignment for %s. Inspect the session before starting a new review", slot.RunID)
		}
		brief := "run.json"
		if obj(status["followup_request"])["delivery"] == "external" {
			brief = "artifacts/re-review.md"
		}
		item := externalInfo(w, filepath.Join(slot.dir, brief))
		item["run_dir"], item["head"] = slot.dir, w["head"]
		entries = append(entries, item)
	}
	emit(object{"review_run": r.dir, "reviewers": entries}, true)
	return nil
}
