package pr

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"ai-harness/internal/core"
	"ai-harness/internal/dispatch"
	"ai-harness/internal/origin"
	"ai-harness/internal/run"
)

func truth(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case bool:
		return x
	case object:
		return len(x) > 0
	case []any:
		return len(x) > 0
	case json.Number:
		n, _ := x.Float64()
		return n != 0
	}
	return true
}

// An inconclusive lookup must not lead to a second worker.
func presence(s object) string {
	name := str(at(s, "worker", "name"))
	if name == "" {
		return "absent"
	}
	if _, err := exec.LookPath("herdr"); err != nil {
		return "unknown"
	}
	if data, err := exec.Command("herdr", "agent", "get", name).Output(); err == nil {
		v, err := core.DecodeJSON(data)
		if err != nil {
			return "unknown"
		}
		if truth(at(v, "result", "agent")) {
			return "present"
		}
		return "absent"
	}
	listing, err := origin.Herdr("agent", "list")
	agents := array(at(listing, "result", "agents"))
	if err != nil || agents == nil {
		return "unknown"
	}
	for _, agent := range agents {
		if at(agent, "name") == name {
			return "present"
		}
	}
	return "absent"
}

func workerPane() string {
	pane, err := origin.CoordinatorPane()
	if err != nil {
		fmt.Println(err)
		return ""
	}
	if !hasTerminal(pane) {
		return ""
	}
	return pane
}

func resend(dir string, s object) string {
	if at(s, "worker", "dispatch_phase") == "assigned" {
		return "worker-present; inspect before takeover"
	}
	args := []string{"resend", dir}
	if id := str(at(s, "worker", "assignment_id")); id != "" {
		args = append(args, "--expected-assignment", id)
	}
	_, err := callDispatch(args...)
	if err == nil {
		return "assignment resent"
	}
	if strings.Contains(err.Error(), claimed) {
		return "assignment resend already claimed"
	}
	return "worker present but assignment resend failed"
}

const skipped = "state changed; skipped"

func reconcileCI(dir string, s, r object, pane func() string) (string, error) {
	const retained = "same-session follow-up retained; inspect before any retry"
	if truth(s["followup_request"]) {
		return retained, nil
	}
	if s["state"] == "queued" && !truth(at(s, "worker", "name")) && at(r, "trigger", "native_watch") == true {
		return "native PR watcher scheduled", spawn("pr-watch", "supervise", dir, pane())
	}
	if pane() == "" {
		return "", nil
	}
	switch presence(s) {
	case "present":
		return resend(dir, s), nil
	case "unknown":
		return "worker presence unknown; skipped", nil
	}

	// An assignment or follow-up can arrive while Herdr is being queried.
	s, err := status(dir)
	if err != nil {
		return "", err
	}
	if truth(s["followup_request"]) {
		return retained, nil
	}
	if !watching(s["state"]) {
		return skipped, nil
	}
	if found := presence(s); found != "absent" {
		return "worker presence " + found + "; skipped", nil
	}
	r, err = spec(dir)
	if err != nil {
		return "", err
	}
	trigger := obj(r["trigger"])
	num := str(trigger["pr_number"])
	if n, ok := trigger["pr_number"].(json.Number); ok {
		num = n.String()
	}
	revision := number(s["revision"], 0)
	if num == "" {
		err = errors.New("github-ci session has no PR number")
	} else {
		url := str(trigger["pr_url"])
		var state string
		if url != "" {
			state = strings.ToUpper(str(view("", url, "state", 10*time.Second)["state"]))
		}
		switch state {
		case "MERGED", "CLOSED":
			return stopWatching(dir, state, revision)
		case "OPEN":
			_, err = launchWorker(dir, num, pane(), revision)
		default:
			return "PR state unknown; skipped", nil
		}
	}
	if err == nil {
		return "worker restarted", nil
	}
	return failedRestart(dir, err.Error(), num == "")
}

func stopWatching(dir, state string, revision int64) (string, error) {
	target, next := "blocked", "reopen the PR and push to watch it again"
	if state == "MERGED" {
		target, next = "cancelled", "none"
	}
	_, err := run.Update(dir, options{
		"--state": {target}, "--actor": {"hook"}, "--summary": {"PR is " + state + "; stopped watching"},
		"--next-action": {next}, "--expected-revision": {fmt.Sprint(revision)},
	})
	if err != nil && errors.Is(err, run.ErrRevisionChanged) {
		return skipped, nil
	}
	return "PR " + state + "; " + target, err
}

func failedRestart(dir, reason string, missing bool) (string, error) {
	switch {
	case strings.Contains(reason, claimed):
		return claimed, nil
	// dispatch-worker runs as a subprocess. Match the same messages it emits.
	case strings.Contains(reason, dispatch.ErrRunChanged.Error()), strings.Contains(reason, dispatch.ErrNotAssignable.Error()):
		return skipped, nil
	}
	target := "blocked"
	if strings.Contains(reason, run.ErrRetryLimit.Error()) {
		target = "failed"
	}
	summary, next, result := "automatic reconcile failed: "+clip(reason, 300), "coordinator inspects the durable run and retries explicitly", "blocked after reconcile failure"
	if missing || target == "failed" {
		summary = "automatic reconcile stopped: " + reason
		next = "coordinator inspects the durable run and decides whether to retry"
		result = target + ": " + reason
	}
	_, err := run.Update(dir, options{"--state": {target}, "--actor": {"hook"}, "--summary": {summary}, "--next-action": {next}})
	return result, err
}
