package pr

import (
	"fmt"
	"rkit/internal/core"
)

func summarize(checks []object) object {
	var pass, skipped, neutral int
	pending := []any{}
	failed := []object{}
	for _, c := range checks {
		switch c["bucket"] {
		case "pass":
			pass++
		case "skipping":
			if c["state"] == "NEUTRAL" {
				neutral++
			} else {
				skipped++
			}
		case "fail", "cancel":
			failed = append(failed, object{"name": c["name"], "workflow": c["workflow"], "bucket": c["bucket"], "link": c["link"]})
		default:
			pending = append(pending, c["name"])
		}
	}
	return object{"total": len(checks), "pass": pass, "skipped": skipped, "neutral": neutral, "fail": len(failed), "pending": len(pending), "failed": failed, "pending_names": pending}
}
func reviewStatus(bot []object, pr object, grace float64) object {
	active, settled := false, true
	var names []any
	for _, c := range bot {
		names = append(names, c["name"])
		active = active || c["bucket"] != "skipping"
		settled = settled && c["bucket"] != "pending"
	}
	if active {
		return object{"source": "check", "settled": settled, "checks": names}
	}
	for _, entry := range core.Array(pr["reviews"]) {
		review := core.Obj(entry)
		if login(core.At(review, "author", "login")) != devin || core.At(review, "commit", "oid") != pr["head"] {
			continue
		}
		switch review["state"] {
		case "APPROVED", "COMMENTED", "CHANGES_REQUESTED":
			return object{"source": "review", "settled": true, "bots": []string{devin}}
		}
	}
	if grace <= 0 {
		return object{"source": "grace-expired", "settled": true, "note": "no review bot was observed on this head"}
	}
	return object{"source": "grace", "settled": false, "grace_left_seconds": int64(grace)}
}

const conflict = "the branch conflicts with its base"
const undetermined = "GitHub has not reported whether the branch can merge into its base"

func (w *watcher) conclude(detail object, d discussion, absent, beforeDeadline bool) (object, error) {
	mergeable := core.Str(detail["mergeable"])
	if len(d.unread) > 0 {
		detail["new_thread_ids"] = []string{}
		return w.event("unreplied-threads", 11, fmt.Sprintf("checks settled but %d review thread(s) are still unreplied", len(d.unread)), detail)
	}
	if mergeable == "UNKNOWN" && w.mergeWaits < 3 && beforeDeadline {
		w.mergeWaits++
		return nil, nil
	}
	if absent && w.state.Observed || len(d.unresolved) > 0 || detail["merge_state"] == "BLOCKED" || detail["review_decision"] == "CHANGES_REQUESTED" || detail["review_decision"] == "REVIEW_REQUIRED" || core.Int(detail["review_requests"], 0) > 0 {
		return w.event("requirements-pending", 16, fmt.Sprintf("Check branch requirements, missing checks and outstanding reviews; %d replied thread(s) are not resolved", len(d.unresolved)), detail)
	}
	if core.At(detail, "checks", "pass") == 0 {
		message := "no CI check reported success for this head. Verify locally."
		if mergeable == "CONFLICTING" {
			message = "no CI check reported success for this head; " + conflict + ", and pull_request workflows do not start until the conflict is resolved."
		} else if absent {
			message = "no CI check appeared for this head; the base branch may be outside CI. Verify locally."
		}
		if mergeable != "MERGEABLE" && mergeable != "CONFLICTING" {
			message += " " + undetermined + "."
		}
		return w.event("settled-no-ci", 12, message, detail)
	}
	bot := "the grace period ended with no review bot check or review on this head"
	switch core.At(detail, "review_bot", "source") {
	case "check":
		bot = "the review bot's check finished"
	case "review":
		bot = "the review bot reviewed this head"
	}
	message := "CI checks settled without failures; " + bot + "; no unreplied review thread"
	if mergeable == "CONFLICTING" {
		message += "; " + conflict
	} else if mergeable != "MERGEABLE" {
		message += "; " + undetermined
	}
	return w.event("settled", 0, message, detail)
}

func assessment(event object) object {
	kind := event["event"]
	verdict, next := "unknown", "refresh-observation"
	switch {
	case kind == "ci-failed":
		verdict, next = "fix", "inspect-failed-jobs"
	case kind == "pr-closed":
		next = "verify-disposition"
	case kind == "api-error" || kind == "error":
		next = "restore-github-access"
	case event["mergeable"] == "CONFLICTING":
		verdict, next = "fix", "resolve-conflict"
	case kind == "unreplied-threads" || kind == "requirements-pending":
		verdict, next = "pending", "inspect-requirements"
	case kind == "local-verification":
		verdict, next = "pending", "start-local-checks-and-watch"
	case kind == "settled-no-ci":
		next = "verify-locally"
	case kind == "timeout":
		verdict, next = "pending", "continue-watching"
	case kind == "settled":
		checks := core.Obj(event["checks"])
		unread, _ := event["unreplied_threads"].([]object)
		unresolved := core.Array(event["replied_unresolved_threads"])
		if event["mergeable"] == "MERGEABLE" && core.Int(checks["pass"], 0) > 0 && checks["pending"] == 0 && checks["fail"] == 0 && core.At(event, "review_bot", "settled") == true && unread != nil && len(unread) == 0 && unresolved != nil && len(unresolved) == 0 && core.Str(event["head_sha"]) != "" {
			verdict, next = "met", "check-merge-authority"
		}
	}
	return object{"goal": "pr-observation", "verdict": verdict, "next": next}
}
