package dispatch

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"rkit/internal/core"
	"rkit/internal/run"
	"strings"
)

func allRuns() []string {
	root := filepath.Join(core.StateRoot(), "runs")
	entries, _ := os.ReadDir(root)
	var dirs []string
	for _, e := range entries {
		dirs = append(dirs, statusDirs(filepath.Join(root, e.Name()))...)
	}
	return dirs
}

func pendingRequest(s object) bool {
	return core.Truth(s["followup_request"]) && core.Obj(s["followup_request"])["outcome"] != "received"
}

func verifyPane(w object, states []string) error {
	name, pane := core.Str(w["name"]), core.Str(w["pane_id"])
	if name == "" || pane == "" {
		return errors.New("Missing worker name or pane")
	}
	if w["coordinator_pane"] == pane {
		return errors.New("Cannot close the coordinator pane")
	}
	terminal := recordedTerminal(w)
	if terminal == "" {
		return errors.New("Missing terminal ID. Cannot verify pane identity.")
	}
	agent, err := get("agent", name)
	if err != nil {
		return fmt.Errorf("Pane kept. Worker %s not found in Herdr.", name)
	}
	if agent["name"] != name || agent["pane_id"] != pane || agent["terminal_id"] != terminal {
		return errors.New("Pane kept. Its occupant changed.")
	}
	if state := core.Str(agent["agent_status"]); !has(state, states...) {
		return fmt.Errorf("Pane kept. Agent state: %s", state)
	}
	info, err := get("pane", pane)
	if err != nil {
		return fmt.Errorf("Pane kept. Cannot verify Herdr pane %s.", pane)
	}
	if info["display_agent"] != "wk:"+name {
		return errors.New("Pane does not belong to a harness worker")
	}
	workspace := core.Str(info["workspace_id"])
	siblings, err := herdr("pane", "list", "--workspace", workspace)
	if err != nil {
		return errors.New("Pane kept. Cannot verify workspace panes.")
	}
	if workspace == "" || len(core.Array(siblings["panes"])) < 2 {
		return errors.New("Cannot close the last pane in the workspace")
	}
	return nil
}

func claimedElsewhere(w object) bool {
	for _, dir := range allRuns() {
		s, err := run.Status(dir)
		if err != nil || run.Terminal(s["state"]) {
			continue
		}
		other := core.Obj(s["worker"])
		if other["pane_id"] == w["pane_id"] && !reflect.DeepEqual(other["assignment_id"], w["assignment_id"]) && recordedTerminal(other) == recordedTerminal(w) {
			return true
		}
	}
	return false
}

// Repeat the live identity checks while holding the same locks as dispatch.
func closeVerified(dir, reason, actor string, states []string, before object) (object, error) {
	w := core.Obj(before["worker"])
	if err := verifyPane(w, states); err != nil {
		return nil, err
	}
	for _, file := range []string{filepath.Join(filepath.Dir(filepath.Dir(dir)), ".panes.lock"), filepath.Join(dir, ".dispatch.lock")} {
		guard, err := core.Lock(file, false)
		if err != nil {
			return nil, errors.New("Dispatch in progress. Retry closing the pane later.")
		}
		defer guard.Close()
	}
	guard, err := core.Lock(filepath.Join(dir, ".state.lock"), true)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	current, err := run.Status(dir)
	if err != nil {
		return nil, err
	}
	if !run.Unchanged(before, current) {
		return nil, errors.New("Pane kept. Session changed during verification.")
	}
	if claimedElsewhere(w) {
		return nil, errors.New("Pane kept. Another session is using it.")
	}
	if err := verifyPane(w, states); err != nil {
		return nil, err
	}
	pane := core.Str(w["pane_id"])
	if _, err := herdr("pane", "close", pane); err != nil {
		return nil, fmt.Errorf("Herdr failed to close pane %s", pane)
	}
	closed := object{"run_dir": dir, "name": w["name"], "pane_id": pane, "terminal_id": recordedTerminal(w), "state": before["state"], "reason": reason}
	body := maps.Clone(closed)
	body["revision"] = before["revision"]
	return closed, core.AppendEvent(dir, "worker.pane_closed", actor, body, 0666)
}

func closeWorker(dir, reason string) (object, error) {
	if strings.TrimSpace(reason) == "" {
		return nil, errors.New("Provide a close reason with --reason")
	}
	s, err := run.Status(dir)
	if err != nil {
		return nil, err
	}
	state := core.Str(s["state"])
	if !has(state, "completed", "cancelled", "failed", "blocked") {
		return nil, fmt.Errorf("Worker active (%s). Wait or cancel the session before closing.", state)
	}
	states := []string{"idle", "done", "blocked"}
	if state == "cancelled" {
		states = append(states, "working")
	} else if pendingRequest(s) {
		return nil, errors.New("Pane kept. Awaiting follow-up delivery.")
	}
	return closeVerified(dir, reason, "coordinator", states, s)
}
