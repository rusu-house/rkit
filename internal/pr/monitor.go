package pr

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"time"

	"rkit/internal/args"
	"rkit/internal/core"
	"rkit/internal/origin"
	"rkit/internal/run"
)

func spawn(argv ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, argv...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
func claim(dir, name string) (*os.File, error) {
	root := filepath.Join(dir, "monitor", name)
	if err := os.MkdirAll(root, 0777); err != nil {
		return nil, err
	}
	lock, err := core.Lock(filepath.Join(root, ".state.lock"), false)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, nil
	}
	return lock, err
}
func notify(added bool, err error) error {
	if added && err == nil {
		run.NotifyInbox()
	}
	return err
}
func monitorSummary(url string, event object) string {
	summary := url + " " + core.Str(event["head_sha"]) + ": " + core.Str(event["message"])
	threads, _ := event["unreplied_threads"].([]object)
	if len(threads) == 0 {
		return summary
	}
	var ids []string
	var keys [][2]any
	for i, t := range threads {
		keys = append(keys, [2]any{t["id"], t["last_comment_id"]})
		if i < 12 {
			ids = append(ids, core.Str(t["id"])+"/"+core.Str(t["last_comment_id"]))
		}
	}
	summary += "; unreplied: " + strings.Join(ids, ", ")
	if len(threads) > len(ids) {
		summary += fmt.Sprintf("; %d total, %x", len(threads), sha256.Sum256([]byte(core.Compact(keys))))
	}
	return summary
}
func observe(dir, url string) (object, *watcher) {
	p, err := parseURL(url)
	if err == nil {
		var w *watcher
		w, err = newWatcher(p, args.Args{Values: map[string][]string{"--run-dir": {dir}}})
		if err == nil {
			w.native = true
			var event object
			event, err = w.observe()
			if err == nil {
				return event, w
			}
		}
	}
	return object{"event": "error", "message": core.Sanitize(err.Error(), 300)}, nil
}
func supervise(dir, pane string) error {
	record, err := run.Spec(dir)
	if err != nil {
		return err
	}
	trigger := core.Obj(record["trigger"])
	if record["kind"] != "github-ci" {
		return errors.New("expected a CI monitoring session")
	}
	initial, err := run.Status(dir)
	if err != nil {
		return err
	}
	attempt := core.Int(initial["attempt"], -1)
	lock, err := claim(dir, fmt.Sprint(attempt))
	if lock == nil {
		return err
	}
	defer lock.Close()
	url := core.Str(trigger["pr_url"])
	for {
		before, err := run.Status(dir)
		if err != nil {
			return err
		}
		_, assigned := core.At(before, "worker", "name").(string)
		if before["state"] != "queued" || core.Int(before["attempt"], -1) != attempt || assigned {
			return nil
		}
		event, watch := observe(dir, url)
		current, err := run.Status(dir)
		if err != nil {
			return err
		}
		if current["state"] != "queued" || current["attempt"] != before["attempt"] || event["event"] == "timeout" {
			continue
		}
		summary := monitorSummary(url, event)
		action, target := monitorAction(event)
		if event["event"] == "ci-failed" {
			if err := notify(run.MonitorEvent(dir, current, summary, action, "")); err != nil {
				return err
			}
			_, err := launchWorker(dir, fmt.Sprint(trigger["pr_number"]), pane, core.Int(current["revision"], 0))
			if err == nil {
				return nil
			}
			if failure := notify(run.MonitorDispatchError(dir, current, err.Error())); failure != nil {
				return failure
			}
			action = "Cannot start CI manager: " + core.Sanitize(err.Error(), 300) + ". Check pr-watch/latest.json and the failed job log."
		}
		delivered, err := run.MonitorEvent(dir, current, summary, action, target)
		if err := notify(delivered, err); err != nil {
			return err
		}
		if target != "" || !delivered {
			return nil
		}
		if watch != nil {
			if err := watch.save(); err != nil {
				return err
			}
		}
	}
}
func monitorAction(event object) (action, target string) {
	target = "blocked"
	switch event["event"] {
	case "ci-failed":
		action = "Inspect the failed jobs in pr-watch/latest.json; diagnosis requested."
	case "pr-closed":
		action = "PR closed before successful CI was recorded."
	case "settled":
		if core.At(event, "assessment", "verdict") == "met" {
			return "No further CI monitoring required.", "completed"
		}
		action = "CI settled, but mergeability is unconfirmed. Inspect the base and conflicts."
	case "unreplied-threads":
		action = "Coordinator reviews the unreplied threads in pr-watch/latest.json."
		if len(core.Array(event["new_thread_ids"])) > 0 {
			target = ""
		}
	case "local-verification":
		return "Start the required local checks for this SHA. Monitoring continues.", ""
	case "requirements-pending":
		action = "Inspect branch requirements and unresolved reviews before proceeding."
	case "settled-no-ci":
		action = "Verify the change locally; no successful CI check was observed."
	default:
		action = "Check GitHub access and restart monitoring."
	}
	return action, target
}

func pendingPath(dir string) string { return filepath.Join(dir, "monitor/push.json") }
func latest(dir string) object {
	event, _ := core.Object(filepath.Join(dir, "pr-watch/latest.json"))
	return event
}
func deferPush(dir, head, pane string) (bool, error) {
	event := latest(dir)
	if event["event"] != "ci-failed" || event["head_sha"] == head {
		return false, nil
	}
	lock, err := core.Lock(filepath.Join(dir, ".state.lock"), true)
	if err != nil {
		return false, err
	}
	current, err := run.Status(dir)
	if err == nil {
		err = core.AtomicJSON(pendingPath(dir), object{"head": head, "failed_head": event["head_sha"], "pane": pane})
	}
	lock.Close()
	if err != nil {
		return false, err
	}
	if current["state"] != "cancelled" {
		err = spawn("pr-monitor", "follow-push", dir)
	}
	return true, err
}
func clearPending(dir string, pending object) error {
	lock, err := core.Lock(filepath.Join(dir, ".state.lock"), true)
	if err != nil {
		return err
	}
	defer lock.Close()
	path := pendingPath(dir)
	if current, _ := core.Object(path); reflect.DeepEqual(current, pending) {
		return os.Remove(path)
	}
	return nil
}

// Keep failure evidence stable until the assigned worker delivers its report.
func followPush(dir string) error {
	lock, err := claim(dir, "handoff")
	if lock == nil {
		return err
	}
	defer lock.Close()
	for {
		pending, err := core.Object(pendingPath(dir))
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		current, err := run.Status(dir)
		if err != nil {
			return err
		}
		state := core.Str(current["state"])
		switch {
		case state == "cancelled" || state == "failed" || latest(dir)["head_sha"] != pending["failed_head"]:
		case state == "completed" || state == "blocked":
			_, err = run.Reopen(dir, options{
				"--actor": {"hook"}, "--summary": {"new head pushed during CI diagnosis"}, "--next-action": {"monitor the new head"},
				"--trigger-json":   {core.Compact(object{"type": "github.pr.pushed", "head_sha": pending["head"]})},
				"--extra-attempts": {"3"}, "--expected-revision": {fmt.Sprint(current["revision"])},
			})
			if err != nil {
				if errors.Is(err, run.ErrRevisionChanged) {
					continue
				}
				return err
			}
			if err := spawn("pr-monitor", "supervise", dir, core.Str(pending["pane"])); err != nil {
				return err
			}
		default:
			time.Sleep(time.Second)
			continue
		}
		if err := clearPending(dir, pending); err != nil {
			return err
		}
	}
}

func callWorker(args ...string) (object, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	b, err := exec.Command(exe, append([]string{"worker"}, args...)...).Output()
	if err != nil {
		if failure, ok := err.(*exec.ExitError); ok {
			return nil, errors.New(cmp.Or(strings.TrimSpace(string(failure.Stderr)), strings.TrimSpace(string(b))))
		}
		return nil, err
	}
	value, err := core.DecodeJSON(b)
	if err != nil {
		return nil, fmt.Errorf("rkit worker: %w", err)
	}
	return core.Obj(value), nil
}

func launchWorker(dir, pr, pane string, revision int64) (object, error) {
	if pane == "" {
		return nil, errors.New("Cannot verify the originating terminal. Automatic dispatch skipped.")
	}
	argv := []string{"start", dir, "--role", "ci-manager", "--name-prefix", "ci_pr_" + pr}
	if revision >= 0 {
		argv = append(argv, "--expected-revision", fmt.Sprint(revision))
	}
	record, err := run.Spec(dir)
	if err != nil {
		return nil, err
	}
	session := core.Str(core.At(record, "coordinator", "session_id"))
	routed, known := core.At(record, "trigger", "session_origin").(bool)
	if !known {
		routed = session != "" && origin.SessionIsRegistered(session)
	}
	if routed {
		argv = append(argv, "--run-coordinator")
	} else {
		argv = append(argv, "--coordinator-pane", pane)
	}
	return callWorker(argv...)
}

func startMonitor(dir, pane, verb string) string {
	if err := spawn("pr-monitor", "supervise", dir, pane); err != nil {
		current, _ := run.Status(dir)
		opts := options{"--state": {"blocked"}, "--actor": {"hook"}, "--summary": {"CI monitor launch failed: " + core.Clip(err.Error(), 300)}, "--next-action": {"inspect the run and retry"}}
		if core.Int(current["attempt"], 0) == 0 {
			opts["--increment-attempt"] = []string{""}
		}
		_, _ = run.Update(dir, opts)
		return "CI monitor launch failed; durable details: " + filepath.Join(dir, "status.json")
	}
	return fmt.Sprintf("CI monitor %s. Durable state: %s. The session that opened the PR owns it until it is ready to merge; when the monitor reports, follow the pr skill.", verb, dir)
}
