package dispatch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"rkit/internal/agent"
	"rkit/internal/args"
	"rkit/internal/core"
	"rkit/internal/run"
	"rkit/internal/shell"
	"strconv"
	"strings"
	"time"
)

func needsProbe(w object, role string) bool {
	return agent.Lookup(core.Str(w["kind"])).Ready != "" && (core.Truth(w["hooks_required"]) || role == "ci-manager")
}
func readiness(w object, role string) error {
	if !needsProbe(w, role) {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	argv := []string{agent.Lookup(core.Str(w["kind"])).Ready}
	if model := core.Str(w["model"]); model != "" {
		argv = append(argv, "--model", model)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, err = command(ctx, exec.CommandContext(ctx, exe, argv...))
	return err
}

func currentAssignment(dir string, requested object) (object, string, error) {
	s, err := run.Status(dir)
	if err != nil {
		return nil, "", err
	}
	if core.Truth(s["followup_request"]) {
		return nil, "", errors.New("Automatic resend disabled. Check the original session for the follow-up.")
	}
	w := core.Obj(s["worker"])
	for _, key := range []string{"name", "pane_id", "assignment_id"} {
		if !reflect.DeepEqual(w[key], requested[key]) {
			return nil, "", errWrongAssignment
		}
	}
	if err := dispatchable(s); err != nil {
		return nil, "", err
	}
	meta, err := run.Spec(dir)
	if err != nil {
		return nil, "", err
	}
	role := roleOf(w, meta)
	if w["dispatch_phase"] != "assigned" {
		repo := cmp.Or(core.Str(meta["cwd"]), dir)
		cwd := cmp.Or(core.Str(w["cwd"]), core.Str(w["worktree"]), repo)
		for _, worker := range []object{w, requested} {
			if err := validateCI(worker["kind"], role, dir, repo, cmp.Or(core.Str(worker["cwd"]), cwd), core.Str(worker["worktree"]) != ""); err != nil {
				return nil, "", err
			}
		}
	}
	return w, role, nil
}

func launch(dir string, w object, argv []string, probe bool) error {
	current, role, err := currentAssignment(dir, w)
	if err != nil {
		return err
	}
	if probe {
		if err := readiness(w, role); err != nil {
			return err
		}
	}
	fresh, _, err := currentAssignment(dir, w)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(fresh, current) {
		return errors.New("Assignment changed before worker startup")
	}
	terminal, err := validateTerminal(w)
	if err != nil {
		return err
	}
	w["terminal_id"] = terminal
	if err := run.SetWorker(dir, w); err != nil {
		return err
	}
	pane, name := core.Str(w["pane_id"]), core.Str(w["name"])
	if _, err := validateTerminal(w); err != nil {
		return err
	}
	if err := startAgent(name, launchKind(core.Str(w["kind"])), pane, argv, terminal); err != nil {
		return err
	}
	_, _ = herdr("pane", "report-metadata", pane, "--source", "rkit", "--display-agent", "wk:"+name)
	return nil
}

func (r request) start(w object, since int64, argv []string, probe bool) (object, int, error) {
	if err := launch(r.dir, w, argv, probe); err != nil {
		return r.failed(w, since, err)
	}
	w["dispatch_phase"] = "started"
	if err := run.SetWorker(r.dir, w); err != nil {
		return r.failed(w, since, err)
	}
	v, err := deliver(r.dir, w, argv, true)
	if err != nil {
		return r.failed(w, since, err)
	}
	return v, 0, nil
}

func (r request) failed(w object, since int64, reason error) (object, int, error) {
	s, _ := run.Status(r.dir)
	latest := core.Obj(s["worker"])
	if r.role == "ci-manager" || s["state"] == "blocked" && core.Int(s["revision"], 0) > since || latest["assignment_id"] != w["assignment_id"] {
		return nil, 1, reason
	}
	if unread(latest) {
		v, err := undelivered(r.dir, latest, r.role, reason)
		return v, 1, err
	}
	failedStart(r.dir, nil, r.role+" failed to start", reason)
	return nil, 1, reason
}

func resumeReceived(dir string, w object) error {
	guard, err := stateLock(dir)
	if err != nil {
		return err
	}
	defer guard.Close()
	s, err := run.Status(dir)
	if err != nil {
		return err
	}
	if s["state"] != "blocked" || core.Obj(s["worker"])["assignment_id"] != w["assignment_id"] {
		return nil
	}
	return run.Note(dir, s, "running", core.Str(w["name"])+" received the assignment", "wait for the worker's report", "", false)
}

func accept(dir string, w object) (object, error) {
	latest, _, err := currentAssignment(dir, w)
	if err != nil {
		return nil, err
	}
	if latest["dispatch_phase"] == "assigned" {
		return latest, nil
	}
	if err := resumeReceived(dir, w); err != nil {
		fmt.Fprintf(os.Stderr, "%s received the assignment but could not return to running: %s\n", core.Str(w["name"]), core.Sanitize(err.Error(), 300))
	}
	w["dispatch_phase"], w["assignment_sent_at"] = "assigned", core.Timestamp()
	return w, run.SetWorker(dir, w)
}
func undelivered(dir string, w object, role string, reason error) (object, error) {
	summary := core.Str(w["name"]) + " did not receive the assignment"
	next := "Check the pane, fix the cause, then run rkit worker start " + shell.Quote(dir) + " --role " + role + " again."
	received, err := failureNote(dir, w, nil, summary, next, reason.Error())
	if err != nil {
		return nil, fmt.Errorf("%w\nCannot mark session as blocked: %s", reason, core.Sanitize(err.Error(), 300))
	}
	if received {
		return accept(dir, w)
	}
	return nil, reason
}

func listen(dir string, w object) string {
	seconds, err := strconv.ParseFloat(os.Getenv("RKIT_RECEIPT_SECONDS"), 64)
	if err != nil || !(seconds >= 0 && seconds <= 3600) {
		seconds = 12
	}
	deadline := time.Now().Add(time.Duration(seconds * float64(time.Second)))
	name, last := core.Str(w["name"]), "unknown"
	for {
		if s, err := run.Status(dir); err == nil && pickedUp(s, w["assignment_id"]) {
			return "received"
		}
		agent, _ := get("agent", name)
		if len(agent) > 0 {
			last = cmp.Or(core.Str(agent["agent_status"]), "unknown")
			if last == "working" && agent["name"] == name && agent["pane_id"] == w["pane_id"] && agent["terminal_id"] == w["terminal_id"] && hosts[core.Str(w["kind"])].workingReceipt && !core.Truth(w["hooks_required"]) {
				return "received"
			}
		} else if presence("agent", name) == "absent" {
			return "gone"
		}
		if time.Now().After(deadline) {
			return last
		}
		poll(500 * time.Millisecond)
	}
}

func readScreen(name, source, lines string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return command(ctx, exec.CommandContext(ctx, "herdr", "agent", "read", name, "--source", source, "--lines", lines))
}

func screenTail(name string) string {
	text, err := readScreen(name, "recent-unwrapped", "12", 15*time.Second)
	if err != nil {
		return "(Cannot read pane: " + core.Sanitize(err.Error(), 500) + ")"
	}
	r := []rune(text)
	return core.Sanitize(string(r[max(len(r)-800, 0):]), 800)
}

func answerStartup(name string) {
	deadline := time.Now().Add(20 * time.Second)
	var last time.Time
	sent := 0
	for time.Now().Before(deadline) {
		text, _ := readScreen(name, "visible", "40", 5*time.Second)
		if strings.Contains(text, "for shortcuts") {
			return
		}
		if sent < 2 && time.Since(last) >= 3*time.Second && strings.Contains(text, "Folder access") && !strings.Contains(text, "Trust and continue") {
			for _, line := range strings.Split(text, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "›") && strings.Contains(line, "Open restricted") {
					_, _ = herdr("agent", "send-keys", name, "enter")
					last = time.Now()
					sent++
					break
				}
			}
		}
		poll(500 * time.Millisecond)
	}
}

// Revalidate the pane and assignment on both sides of the agent lookup.
// A hook receipt racing this check makes this delivery a no-op.
func send(dir string, w object, text string) (object, error) {
	name, pane := core.Str(w["name"]), core.Str(w["pane_id"])
	if startup := hosts[core.Str(w["kind"])].startup; startup != nil && w["private_review_copy"] == true {
		startup(name)
	}
	current, _, err := currentAssignment(dir, w)
	if err != nil || current["dispatch_phase"] == "assigned" {
		return current, err
	}
	terminal, err := validateTerminal(current)
	if err != nil {
		return nil, err
	}
	agent, err := get("agent", name)
	if err != nil {
		return nil, err
	}
	if agent["name"] != name || agent["pane_id"] != pane || agent["terminal_id"] != terminal {
		return nil, errors.New("Delivery target changed")
	}
	latest, _, err := currentAssignment(dir, w)
	if err != nil || latest["dispatch_phase"] == "assigned" {
		return latest, err
	}
	if recorded := recordedTerminal(latest); recorded != "" && recorded != terminal {
		return nil, errors.New("Delivery target changed")
	}
	w["terminal_id"] = terminal
	if _, err := validateTerminal(w); err != nil {
		return nil, err
	}
	s, err := run.Status(dir)
	if err != nil {
		return nil, err
	}
	if pickedUp(s, w["assignment_id"]) {
		return accept(dir, w)
	}
	_, err = herdr("agent", "prompt", name, text)
	return nil, err
}

func deliver(dir string, w object, argv []string, restart bool) (object, error) {
	current, role, err := currentAssignment(dir, w)
	if err != nil || current["dispatch_phase"] == "assigned" {
		return current, err
	}
	if !restart {
		probe := w
		if needsProbe(current, role) {
			probe = object{"kind": current["kind"], "hooks_required": current["hooks_required"], "model": w["model"]}
		}
		if err := readiness(probe, role); err != nil {
			return nil, err
		}
	}
	text, err := assignmentPrompt(dir, w, current, role)
	if err != nil {
		return nil, err
	}
	deliveries := 1
	if restart {
		deliveries = 3
	}
	name, outcome := core.Str(w["name"]), ""
	for range deliveries {
		if assigned, err := send(dir, w, text); err != nil || assigned != nil {
			return assigned, err
		}
		outcome = listen(dir, w)
		switch outcome {
		case "received":
			return accept(dir, w)
		case "gone":
			if !restart {
				return undelivered(dir, w, role, fmt.Errorf("%s exited before reading the assignment. Dispatch again.", name))
			}
			if err := waitShell(core.Str(w["pane_id"]), 8*time.Second); err != nil {
				return nil, err
			}
			if err := launch(dir, w, argv, true); err != nil {
				return nil, err
			}
		case "idle", "done":
		default:
			return undelivered(dir, w, role, fmt.Errorf("%s did not receive the assignment (state: %s). Check the pane:\n%s", name, outcome, screenTail(name)))
		}
	}
	return undelivered(dir, w, role, fmt.Errorf("%s did not receive the assignment after %d attempts (%s):\n%s", name, deliveries, outcome, screenTail(name)))
}

func resend(dir string, o args.Args) (object, error) {
	guard, err := claim(dir)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	s, err := run.Status(dir)
	if err != nil {
		return nil, err
	}
	w := core.Obj(s["worker"])
	if !core.Truth(w["assignment_id"]) {
		return nil, errors.New("Session has no assigned worker")
	}
	if o.Has("--expected-assignment") && w["assignment_id"] != o.Get("--expected-assignment") {
		return nil, errWrongAssignment
	}
	return deliver(dir, w, nil, false)
}
