package dispatch

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"rkit/internal/core"
	"rkit/internal/origin"
	"slices"
	"strconv"
	"strings"
	"time"
)

func poll(interval time.Duration) {
	scale, _ := strconv.ParseFloat(strings.TrimSpace(os.Getenv("RKIT_POLL_SCALE")), 64)
	if scale > 0 && scale <= 1 {
		interval = time.Duration(float64(interval) * scale)
	}
	time.Sleep(interval)
}

func herdr(argv ...string) (object, error) {
	result, err := origin.Herdr(argv...)
	return core.Obj(result["result"]), err
}

func get(kind, target string) (object, error) {
	row, err := herdr(kind, "get", target)
	return core.Obj(row[kind]), err
}

func recordedTerminal(worker object) string {
	return cmp.Or(core.Str(worker["terminal_id"]), core.Str(core.Obj(worker["preview_binding"])["terminal_id"]))
}

func lookup(items []any, key string, id any) (string, object) {
	if items == nil {
		return "unknown", nil
	}
	for _, item := range items {
		if core.Str(core.Obj(item)[key]) == core.Str(id) {
			return "present", core.Obj(item)
		}
	}
	return "absent", nil
}

func paneTerminal(id string) (string, error) {
	pane, err := get("pane", id)
	if err != nil {
		return "", err
	}
	if pane["pane_id"] != id {
		return "", errors.New("Worker pane no longer exists")
	}
	return core.Str(pane["terminal_id"]), nil
}

func validateTerminal(worker object) (string, error) {
	observed, err := paneTerminal(core.Str(worker["pane_id"]))
	if err != nil {
		return "", err
	}
	expected := recordedTerminal(worker)
	if observed == "" || expected != "" && expected != observed {
		return "", errors.New("Worker pane terminal changed")
	}
	return observed, nil
}

var errShellBusy = errors.New("Shell not ready")

func waitShell(id string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		row, err := herdr("pane", "process-info", "--pane", id)
		if err != nil {
			return err
		}
		info := core.Obj(row["process_info"])
		if core.Truth(info["shell_pid"]) && info["foreground_process_group_id"] == info["shell_pid"] {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w in pane %s. Foreground process: %s", errShellBusy, id, core.Compact(info["foreground_processes"]))
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func startAgent(name, kind, pane string, argv []string, terminal string) error {
	deadline := time.Now().Add(10 * time.Second)
	args := append([]string{"agent", "start", name, "--kind", kind, "--pane", pane, "--"}, argv...)
	for {
		_, err := herdr(args...)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) || !strings.Contains(err.Error(), "agent_pane_busy") && !strings.Contains(err.Error(), "agent_start_input_failed") {
			return err
		}
		poll(500 * time.Millisecond)
		if terminal != "" {
			now, err := paneTerminal(pane)
			if err != nil {
				return err
			}
			if now != terminal {
				return errors.New("Worker pane terminal changed")
			}
		}
	}
}

func envArgs(env bindings) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	args := []string{"--env", "DISABLE_AUTO_UPDATE=true"}
	for _, k := range keys {
		args = append(args, "--env", k+"="+env[k])
	}
	return append(args, "--no-focus")
}

func createTab(workspace, label, cwd string, env bindings) (object, error) {
	args := []string{"tab", "create", "--workspace", workspace, "--cwd", cwd, "--label", label}
	return herdr(append(args, envArgs(env)...)...)
}
