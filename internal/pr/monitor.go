package pr

import (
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

	"ai-harness/internal/args"
	"ai-harness/internal/core"
	"ai-harness/internal/run"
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
func status(dir string) (object, error) { return core.Object(filepath.Join(dir, "status.json")) }
func spec(dir string) (object, error)   { return core.Object(filepath.Join(dir, "run.json")) }
func notify(added bool, err error) error {
	if added && err == nil {
		run.NotifyInbox()
	}
	return err
}
func monitorSummary(url string, event object) string {
	summary := url + " " + str(event["head_sha"]) + ": " + str(event["message"])
	threads, _ := event["unreplied_threads"].([]object)
	if len(threads) == 0 {
		return summary
	}
	var ids []string
	var keys [][2]any
	for i, t := range threads {
		keys = append(keys, [2]any{t["id"], t["last_comment_id"]})
		if i < 12 {
			ids = append(ids, str(t["id"])+"/"+str(t["last_comment_id"]))
		}
	}
	summary += "; unreplied: " + strings.Join(ids, ", ")
	if len(threads) > len(ids) {
		summary += fmt.Sprintf("; %d total, %x", len(threads), sha256.Sum256([]byte(compact(keys))))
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
	record, err := spec(dir)
	if err != nil {
		return err
	}
	trigger := obj(record["trigger"])
	if record["kind"] != "github-ci" || trigger["native_watch"] != true {
		return errors.New("expected a native CI monitoring session")
	}
	initial, err := status(dir)
	if err != nil {
		return err
	}
	attempt := number(initial["attempt"], -1)
	lock, err := claim(dir, fmt.Sprint(attempt))
	if lock == nil {
		return err
	}
	defer lock.Close()
	url := str(trigger["pr_url"])
	for {
		before, err := status(dir)
		if err != nil {
			return err
		}
		_, assigned := at(before, "worker", "name").(string)
		if before["state"] != "queued" || number(before["attempt"], -1) != attempt || assigned {
			return nil
		}
		event, watch := observe(dir, url)
		current, err := status(dir)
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
			_, err := launchWorker(dir, fmt.Sprint(trigger["pr_number"]), pane, number(current["revision"], 0))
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
		if at(event, "assessment", "verdict") == "met" {
			return "No further CI monitoring required.", "completed"
		}
		action = "CI settled, but mergeability is unconfirmed. Inspect the base and conflicts."
	case "unreplied-threads":
		action = "Coordinator reviews the unreplied threads in pr-watch/latest.json."
		if len(array(event["new_thread_ids"])) > 0 {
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
	current, err := status(dir)
	if err == nil {
		err = core.AtomicJSON(pendingPath(dir), object{"head": head, "failed_head": event["head_sha"], "pane": pane})
	}
	lock.Close()
	if err != nil {
		return false, err
	}
	if current["state"] != "cancelled" {
		err = spawn("pr-watch", "follow-push", dir, pane)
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
		current, err := status(dir)
		if err != nil {
			return err
		}
		state := str(current["state"])
		switch {
		case state == "cancelled" || state == "failed" || latest(dir)["head_sha"] != pending["failed_head"]:
		case state == "completed" || state == "blocked":
			_, err = run.Reopen(dir, options{
				"--actor": {"hook"}, "--summary": {"new head pushed during CI diagnosis"}, "--next-action": {"monitor the new head"},
				"--trigger-json":   {compact(object{"type": "github.pr.pushed", "head_sha": pending["head"]})},
				"--extra-attempts": {"3"}, "--expected-revision": {fmt.Sprint(current["revision"])},
			})
			if err != nil {
				if errors.Is(err, run.ErrRevisionChanged) {
					continue
				}
				return err
			}
			if err := spawn("pr-watch", "supervise", dir, str(pending["pane"])); err != nil {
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
