package run

import (
	"ai-harness/internal/agents"
	"ai-harness/internal/core"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

func response(data obj) string {
	var text []string
	response := data["tool_response"]
	if s, ok := response.(string); ok {
		text = append(text, s)
	} else {
		for _, k := range []string{"stdout", "stderr", "output", "error"} {
			if s, ok := object(response)[k].(string); ok {
				text = append(text, s)
			}
		}
	}
	if s, ok := data["error"].(string); ok {
		text = append(text, s)
	}
	return strings.Join(text, "\n")
}

func fragment(text string, start byte, valid func(any) bool) any {
	for i := range text {
		if text[i] != start {
			continue
		}
		var v any
		d := json.NewDecoder(strings.NewReader(text[i:]))
		d.UseNumber()
		if d.Decode(&v) == nil && valid(v) {
			return v
		}
	}
	return nil
}

func watchArgs(argv []string, pr, command string) bool {
	if len(argv) < 4 || !trusted(argv[0]) || (argv[1] != "pr" && argv[1] != "pr-watch") || argv[2] != "watch" || argv[3] != pr {
		return false
	}
	words, ok := agents.Words(command)
	if !ok {
		return false
	}
	for len(words) > 3 && words[0] == "cd" && words[2] == "&&" {
		words = words[3:]
	}
	if len(words) == 0 || agents.Assignment(words[0]) {
		return false
	}
	for i := 4; i < len(argv); i++ {
		flag, value, inline := strings.Cut(argv[i], "=")
		if !inline {
			i++
			if i >= len(argv) {
				return false
			}
			value = argv[i]
		}
		n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil || math.IsNaN(n) {
			return false
		}
		switch flag {
		case "--timeout":
			if n < 1 || n > 600 {
				return false
			}
		case "--interval":
			if n < 10 || n > 300 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

var anyPR = regexp.MustCompile(`https://github\.com/[^\s/]+/[^\s/]+/pull/\d+`)

func (h workerHook) checkCI(hook string) {
	argv := h.foreground()
	if len(argv) < 3 {
		return
	}
	raw := str(object(h.data["tool_input"])["command"])
	r, err := readRun(h.dir)
	if err != nil {
		return
	}
	pr := str(object(r["trigger"])["pr_url"])
	if pr == "" {
		return
	}
	if watchArgs(argv, pr, raw) {
		h.watchEvent(pr, hook)
	} else if slices.Equal(argv[:3], []string{"gh", "pr", "checks"}) && slices.Equal(anyPR.FindAllString(raw, -1), []string{pr}) && slices.Contains(argv, "--json") && slices.Contains(argv, "bucket,name,state,link") && !slices.Contains(argv, "--watch") && !slices.Contains(argv, "--web") {
		h.checkPoll(hook)
	}
}
func plain(v any) string {
	switch v {
	case nil:
		return "None"
	case true:
		return "True"
	case false:
		return "False"
	}
	return fmt.Sprint(v)
}
func watchEvidence(event obj) []string {
	lines := []string{fmt.Sprintf("pr_watch event=%s exit=%s: %s", plain(event["event"]), plain(event["exit_code"]), core.Sanitize(str(event["message"]), 300))}
	if head, ok := event["head_sha"].(string); ok {
		lines = append(lines, "head: "+core.Sanitize(head, 64))
	}
	checks := object(event["checks"])
	if truth(checks) {
		text := fmt.Sprintf("checks total=%s pass=%s fail=%s pending=%s", plain(checks["total"]), plain(checks["pass"]), plain(checks["fail"]), plain(checks["pending"]))
		for _, k := range []string{"skipped", "neutral"} {
			if n, ok := checks[k].(json.Number); ok && number(n, -1) >= 0 {
				text += " " + k + "=" + n.String()
			}
		}
		lines = append(lines, text)
	}
	failed := array(checks["failed"])
	for _, v := range failed[:min(10, len(failed))] {
		check := object(v)
		lines = append(lines, "failed: "+core.Sanitize(str(check["name"]), 120)+" "+core.Sanitize(str(check["link"]), 300))
	}
	if n := len(array(event["unreplied_threads"])); n > 0 {
		lines = append(lines, fmt.Sprintf("unreplied threads=%d (details: pr-watch/latest.json)", n))
	}
	return lines
}
func (h workerHook) waitForCI(summary, action string, evidence []string) {
	s, err := status(h.dir)
	if err == nil && s["state"] != "waiting" {
		_ = h.checkpoint("waiting", summary, action, display{done: []string{}, blockers: []string{}, evidence: evidence})
	}
}
func (h workerHook) attention(summary, action string, d display) {
	if h.checkpoint("blocked", summary, action, d) == nil {
		_ = h.notice("attention", "", "")
	}
}

var ciReasons = map[string]struct{ summary, action, decision string }{
	"ci-failed":            {"PR checks failed", "classify the failure from `gh run view --log-failed` and report a diagnosis", "Coordinator decides whether to start a fixing worker after diagnosis."},
	"unreplied-threads":    {"PR has unreplied review threads", "write a triage table (adopt / reject / needs human) with reasons in the final report", "Coordinator reviews the triage; rejections and deferrals go to the human."},
	"requirements-pending": {"PR requirements or reviews are outstanding", "inspect required checks and review threads", "Coordinator confirms branch requirements and resolves outstanding reviews."},
	"settled-no-ci":        {"CI produced no verification result for this head", "run the project's checks locally before merging", "Coordinator arranges local verification; CI gave no signal for this head."},
	"pr-closed":            {"PR is no longer open", "report the PR state; nothing is left to watch", "Coordinator confirms whether the run should be closed."},
	"api-error":            {"GitHub could not be read by the PR watcher", "verify GitHub access/network and run the watcher again", "Coordinator decides whether the error is transient or needs human access."},
	"failed":               {"PR watcher failed without a structured event", "verify the watcher command and GitHub access, then run it again", "Coordinator decides whether the failure is transient."},
}

func (h workerHook) watchEvent(pr, hook string) {
	event := object(fragment(response(h.data), '{', func(v any) bool { _, ok := object(v)["event"]; return ok && object(v)["pr_url"] == pr }))
	kind := str(event["event"])
	evidence := []string{"No watcher event JSON was found."}
	if event != nil {
		evidence = watchEvidence(event)
	}
	assessment, present := event["assessment"]
	if kind == "settled" && hook == "PostToolUse" && event["exit_code"] == json.Number("0") && (!present || object(assessment)["verdict"] == "met") {
		_ = h.checkpoint("completed", "PR checks settled and no review thread is unreplied", "none", display{done: []string{core.Sanitize(str(event["message"]), 300)}, evidence: evidence, blockers: []string{}})
		return
	}
	if kind == "timeout" || kind == "local-verification" {
		h.waitForCI("PR checks or review are still in progress", "run the same PR watcher command again", evidence)
		return
	}
	if kind == "settled" {
		kind = "requirements-pending"
	}
	reason, ok := ciReasons[kind]
	if !ok || kind == "failed" {
		if hook != "PostToolUseFailure" {
			return
		}
		reason = ciReasons["failed"]
	}
	h.attention(reason.summary, reason.action, display{done: []string{}, evidence: evidence, blockers: []string{reason.summary}, decision: reason.decision})
}
func (h workerHook) checkPoll(hook string) {
	buckets := fragment(response(h.data), '[', func(v any) bool {
		for _, row := range array(v) {
			if _, ok := object(row)["bucket"]; !ok {
				return false
			}
		}
		return true
	})
	if buckets != nil {
		pending := len(array(buckets)) == 0
		for _, row := range array(buckets) {
			switch strings.ToLower(str(object(row)["bucket"])) {
			case "fail", "cancel":
				h.attention("PR checks did not pass", "inspect failed check logs and return a concise diagnosis", display{done: []string{"PR checks reached a non-passing result."}, evidence: []string{"The exact-target JSON poll reported a fail/cancel bucket; raw output was not persisted."}, blockers: []string{"One or more checks failed, or GitHub returned a deterministic error."}, decision: "Coordinator decides whether to start a fixing worker after diagnosis."})
				return
			case "pending":
				pending = true
			}
		}
		if pending {
			h.waitForCI("PR checks are still pending", "run the PR watcher instead of polling checks by hand", []string{"The JSON poll reported pending checks or no registered checks yet."})
			return
		}
	}
	if hook == "PostToolUseFailure" {
		h.attention("GitHub check polling failed without structured check state", "verify GitHub access/network and retry the exact-target JSON poll", display{done: []string{}, evidence: []string{"The poll returned no trusted bucket JSON; raw error text was not persisted."}, blockers: []string{"GitHub check state could not be classified deterministically."}, decision: "Coordinator decides whether the error is transient or needs human access."})
	}
}
