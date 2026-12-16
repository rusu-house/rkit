package pr

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"rkit/internal/core"
	"rkit/internal/dispatch"
	"rkit/internal/origin"
	"rkit/internal/run"
)

// An inconclusive lookup must not lead to a second worker.
func presence(s object) string {
	name := core.Str(core.At(s, "worker", "name"))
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
		if core.Truth(core.At(v, "result", "agent")) {
			return "present"
		}
		return "absent"
	}
	listing, err := origin.Herdr("agent", "list")
	agents := core.Array(core.At(listing, "result", "agents"))
	if err != nil || agents == nil {
		return "unknown"
	}
	for _, agent := range agents {
		if core.At(agent, "name") == name {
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
	if core.At(s, "worker", "dispatch_phase") == "assigned" {
		return "worker-present; inspect before takeover"
	}
	args := []string{"resend", dir}
	if id := core.Str(core.At(s, "worker", "assignment_id")); id != "" {
		args = append(args, "--expected-assignment", id)
	}
	_, err := callWorker(args...)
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
	if core.Truth(s["followup_request"]) {
		return retained, nil
	}
	if s["state"] == "queued" && !core.Truth(core.At(s, "worker", "name")) {
		return "PR monitor scheduled", spawn("pr-monitor", "supervise", dir, pane())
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
	s, err := run.Status(dir)
	if err != nil {
		return "", err
	}
	if core.Truth(s["followup_request"]) {
		return retained, nil
	}
	if !watching(s["state"]) {
		return skipped, nil
	}
	if found := presence(s); found != "absent" {
		return "worker presence " + found + "; skipped", nil
	}
	r, err = run.Spec(dir)
	if err != nil {
		return "", err
	}
	trigger := core.Obj(r["trigger"])
	num := core.Str(trigger["pr_number"])
	if n, ok := trigger["pr_number"].(json.Number); ok {
		num = n.String()
	}
	revision := core.Int(s["revision"], 0)
	if num == "" {
		err = errors.New("github-ci session has no PR number")
	} else {
		url := core.Str(trigger["pr_url"])
		var state string
		if url != "" {
			state = strings.ToUpper(core.Str(view("", url, "state", 10*time.Second)["state"]))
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
	// worker start runs as a subprocess. Match the same messages it emits.
	case strings.Contains(reason, dispatch.ErrRunChanged.Error()), strings.Contains(reason, dispatch.ErrNotAssignable.Error()):
		return skipped, nil
	}
	target := "blocked"
	if strings.Contains(reason, run.ErrRetryLimit.Error()) {
		target = "failed"
	}
	summary, next, result := "automatic reconcile failed: "+core.Clip(reason, 300), "coordinator inspects the durable run and retries explicitly", "blocked after reconcile failure"
	if missing || target == "failed" {
		summary = "automatic reconcile stopped: " + reason
		next = "coordinator inspects the durable run and decides whether to retry"
		result = target + ": " + reason
	}
	_, err := run.Update(dir, options{"--state": {target}, "--actor": {"hook"}, "--summary": {summary}, "--next-action": {next}})
	return result, err
}
