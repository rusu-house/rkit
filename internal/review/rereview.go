package review

import (
	"errors"
	"fmt"
	"path/filepath"
	"rkit/internal/args"
	"rkit/internal/core"
	"rkit/internal/dispatch"
	"rkit/internal/run"
	"slices"
	"strconv"
	"strings"
)

type recheck struct {
	reviewer
	round                          int
	since, base, head, diff, table string
}

// rechecks asks only the reviewers who still have something open. When everyone
// has passed, the one who read furthest checks the new commits.
func (r reviewRun) rechecks(head string) ([]recheck, error) {
	l := r.project(r.recorded(), head)
	named := map[string]bool{}
	for _, reason := range l.blockers() {
		if reason.Code == "open-must-fix" {
			return nil, fmt.Errorf("Unresolved must-fix findings: %s. Run review dispose first.", strings.Join(reason.Findings, ", "))
		}
		for _, who := range reason.Reviewers {
			named[who] = true
		}
		for _, f := range l.Findings {
			if slices.Contains(reason.Findings, f.ID) {
				named[f.Reviewer] = true
			}
		}
	}
	var wanted []recheck
	since := map[string]string{}
	requests := core.Array(read(r.dir, requestsFile)["requests"])
	for _, rv := range l.Reviewers {
		if rv.dir == "" {
			continue
		}
		since[rv.ID] = core.Str(r.trigger["head"])
		heads := r.reach(requests, rv)
		for i := len(heads) - 1; i >= 0; i-- {
			if ancestor(core.Str(r.spec["cwd"]), heads[i], head) {
				since[rv.ID] = heads[i]
				break
			}
		}
	}
	if !r.covers(head) {
		for _, rv := range l.Reviewers {
			if rv.last().Verdict != pass {
				named[rv.ID] = true
			}
		}
		for _, f := range l.Findings {
			if core.Obj(f.Disposition)["kind"] == "fixed" && !l.confirmed(f) {
				named[f.Reviewer] = true
			}
		}
		if len(named) == 0 && len(l.Reviewers) > 0 {
			covered := r.covered()
			i := max(0, slices.IndexFunc(l.Reviewers, func(rv reviewer) bool { return since[rv.ID] == covered }))
			named[l.Reviewers[i].ID] = true
		}
	}
	for _, rv := range l.Reviewers {
		if from, ok := since[rv.ID]; ok && named[rv.ID] {
			base := r.mergedBase(from, head)
			wanted = append(wanted, recheck{rv, len(rv.Rounds) + 1, from, base, head, diffCommand(from, base, head), l.table(rv.ID)})
		}
	}
	return wanted, nil
}

func (r reviewRun) rereview(a args.Args) error {
	cwd, branch := core.Str(r.spec["cwd"]), r.branch()
	if r.trigger["native"] == true {
		if err := nativeCoordinator(); err != nil {
			return err
		}
	}
	head := r.tip()
	if head == "" {
		return refuse("Branch %s missing in author worktree: %s", branch, cwd)
	}
	start := core.Str(r.trigger["head"])
	if !ancestor(cwd, start, head) {
		return refuse("Review commit %s is not an ancestor of HEAD %s. Run review start again.", core.Clip(start, 12), core.Clip(head, 12))
	}
	wanted, err := r.rechecks(head)
	if err != nil {
		return err
	}
	if len(wanted) == 0 {
		return refuse("No new commits or blockers. Run finish on the parent review.")
	}
	if _, done := counted(filepath.Dir(r.dir), cwd, branch, head); done >= reviewLimit {
		return r.limit(done)
	}
	note := ""
	if a.Has("--note") {
		note = "\n\n実装エージェントから: " + core.Sanitize(a.Get("--note"), 2000)
	}
	var sent []object
	var result error
	for _, check := range wanted {
		path := filepath.Join(check.dir, "artifacts/re-review.md")
		entry := object{"reviewer": check.ID, "run_dir": check.dir, "round": check.round}
		req := object{"reviewer": check.ID, "run_dir": check.dir, "round": check.round, "since": check.since, "head": head, "at": core.Timestamp()}
		response, err := check.ask(cwd, branch, path, note, func(header string) error { req["report_header"] = header; return r.saveCoverage(req, "") })
		if err != nil {
			entry["error"] = core.Sanitize(err.Error(), 300)
		} else {
			entry["diff"], entry["brief"], entry["wake"] = check.diff, path, response["wake"]
			if info := core.Obj(response["external"]); info != nil {
				delete(entry, "wake")
				for key, v := range info {
					entry[key] = v
				}
			}
			if response["external"] == nil {
				if err := r.saveCoverage(req, ""); err != nil {
					entry["error"] = "Request sent but could not be recorded. This round will not count for landing: " + core.Sanitize(err.Error(), 300)
				}
			}
		}
		if entry["error"] != nil {
			result = refusal("")
		}
		sent = append(sent, entry)
	}
	if r.trigger["native"] == true && result == nil {
		result = runReviewers(sent)
	}
	core.PrintJSON(object{"review_run": r.dir, "head": head, "reviewers": sent}, true)
	return result
}

func (c recheck) ask(cwd, branch, path, note string, record func(string) error) (object, error) {
	guard, err := core.Lock(filepath.Join(c.dir, ".rereview.lock"), true)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	status, err := run.Status(c.dir)
	if err != nil {
		return nil, err
	}
	state := status["state"]
	_, report := status["report_evidence"]
	answered := state == "completed" || (state == "blocked" || state == "waiting") && report
	outcome := core.Obj(status["followup_request"])["outcome"]
	if !answered || outcome == "pending" || outcome == "uncertain" {
		return nil, errors.New("Reviewer busy or awaiting delivery. Wait for the report before retrying.")
	}
	if len(rounds(c.dir))+1 != c.round {
		return nil, errors.New("Report arrived during preparation. Retry rereview.")
	}
	w := core.Obj(status["worker"])
	trigger := core.Obj(read(c.dir, "run.json")["trigger"])
	files := ""
	if w["private_review_copy"] == true && trigger["native"] != true {
		short := core.Clip(c.head, 12)
		moved, err := dispatch.Advance(cwd, core.Str(w["cwd"]), c.head)
		if err != nil {
			return nil, fmt.Errorf("Cannot fetch %s into the review copy: %w", short, err)
		}
		if !moved && w["external"] == true {
			return nil, errors.New("Restore the external review checkout before retrying")
		}
		if moved {
			files = "作業用コピーは `" + short + "` の内容に更新済み。"
		} else {
			files = "作業用コピーに未コミットの変更が残っているため、前回の状態を維持している。修正後の内容は `git show " + short + ":<path>` で読み、実行して確かめられない指摘は「確かめられない」にする。"
		}
	}
	rules, err := criteria(cwd, core.Str(trigger["target"]))
	if err != nil {
		return nil, err
	}
	text := fmt.Sprintf("%s\n## 今回の依頼\n\n%d 回目の報告として書く。確認対象は `%s`（ブランチ %s）。%s%s\n\n### 前回までの指摘と実装エージェントの対応\n\n%s\n", playbook("re-review")+rules, c.round, c.diff, branch, files, note, c.table)
	if err := core.AtomicText(path, []byte(text)); err != nil {
		return nil, err
	}
	brief := fmt.Sprintf("再レビューの依頼。%s を読み、その手順と報告形式に従う。確認対象は `%s`。", core.RealPath(path), c.diff)
	dir, err := filepath.Abs(c.dir)
	if err != nil {
		return nil, callerError(err)
	}
	rev, err := strconv.ParseInt(fmt.Sprint(status["revision"]), 10, 64)
	if err != nil {
		return nil, callerError(err)
	}
	if trigger["external"] == true {
		if w["external"] != true || w["private_review_copy"] != true {
			return nil, errors.New("Restore the external review checkout before retrying")
		}
		next, err := externalWorker(dir, core.Str(w["cwd"]), c.head, w)
		if err != nil {
			return nil, err
		}
		next["review_since"], next["review_base"] = c.since, c.base
		// A pending request must always have a durable coverage record.
		// An interrupted preparation without a report cannot establish coverage.
		if err = record(core.Str(next["report_header"])); err != nil {
			return nil, err
		}
		if _, err = run.PrepareExternalReview(dir, rev, brief, next); err != nil {
			return nil, err
		}
		return object{"external": externalInfo(next, path)}, nil
	}
	result, err := dispatch.SendFollowup(dir, brief, rev, core.Str(w["assignment_id"]), true)
	if err != nil {
		return nil, callerError(err)
	}
	return result, nil
}
