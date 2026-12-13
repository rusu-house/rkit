package dispatch

import (
	"ai-harness/internal/run"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
)

type candidate struct{ stamp, pane, name string }

// Only a completed run with explicit context release can donate its pane.
// Refuse ambiguous ownership and re-read both ledgers before sending a key.
func (r request) recycle(s seat, tabs []tab) (string, string) {
	panes := map[string]object{}
	for _, tab := range tabs {
		for _, p := range tab.panes {
			if truth(p["agent"]) && p["pane_id"] != r.coordinator {
				panes[str(p["pane_id"])] = p
			}
		}
	}
	if len(panes) < count("AI_HARNESS_WORKER_SLOTS", 3, 1) {
		return "", ""
	}
	dirs := statusDirs(filepath.Dir(r.dir))
	claimed := map[string]bool{}
	var released []candidate
	for _, dir := range dirs {
		st, err := status(dir)
		if err != nil {
			continue
		}
		w := obj(st["worker"])
		id, name := str(w["pane_id"]), str(w["name"])
		p := panes[id]
		if p == nil {
			continue
		}
		if !run.Terminal(st["state"]) {
			claimed[id] = true
			continue
		}
		if run.ContextReleased(st) && regular(filepath.Join(dir, "report.md")) && has(str(p["agent_status"]), "idle", "done") && has(str(w["coordinator_pane"]), "", r.coordinator) && (name == "" || p["display_agent"] == nil || p["display_agent"] == "wk:"+name) {
			released = append(released, candidate{str(st["updated_at"]), id, name})
		}
	}
	slices.SortFunc(released, func(a, b candidate) int {
		if a.stamp != b.stamp {
			return strings.Compare(a.stamp, b.stamp)
		}
		if a.pane != b.pane {
			return strings.Compare(a.pane, b.pane)
		}
		return strings.Compare(a.name, b.name)
	})
	for _, c := range released {
		if claimed[c.pane] {
			continue
		}
		if c.reuse(dirs, r.coordinator, s) {
			return c.pane, str(panes[c.pane]["tab_id"])
		}
		break
	}
	return "", ""
}
func (c candidate) reuse(dirs []string, coordinator string, s seat) bool {
	var before object
	var dir string
	for _, path := range dirs {
		st, err := status(path)
		if err != nil {
			return false
		}
		w := obj(st["worker"])
		if w["pane_id"] == c.pane && w["name"] == c.name && run.ContextReleased(st) {
			if before != nil {
				return false
			}
			dir, before = path, st
		}
	}
	if before == nil {
		return false
	}
	for _, file := range []string{".dispatch.lock", ".state.lock"} {
		guard, err := lock(filepath.Join(dir, file), 0)
		if err != nil {
			return false
		}
		defer guard.Close()
	}
	unchanged := func() bool {
		now, err := status(dir)
		for _, k := range []string{"coordinator_seen", "stalled"} {
			delete(now, k)
			delete(before, k)
		}
		return err == nil && reflect.DeepEqual(now, before)
	}
	if !unchanged() {
		return false
	}
	w := obj(before["worker"])
	terminal := recordedTerminal(w)
	if terminal == "" || w["coordinator_pane"] != coordinator {
		return false
	}
	if observed, err := validateTerminal(w); err != nil || observed != terminal {
		return false
	}
	a, err := get("agent", c.name)
	if err != nil || a["name"] != c.name || a["pane_id"] != c.pane || a["terminal_id"] != terminal || !has(str(a["agent_status"]), "idle", "done") {
		return false
	}
	data, err := os.ReadFile(filepath.Join(dir, "report.md"))
	if err != nil || strings.TrimSpace(string(data)) == "" || !unchanged() {
		return false
	}
	for range 2 {
		if _, err := herdr("pane", "send-keys", c.pane, "ctrl+c"); err != nil {
			return false
		}
		if err := waitShell(c.pane, 4*time.Second); err != nil {
			if !errors.Is(err, errShellBusy) {
				return false
			}
			continue
		}
		if id, err := paneTerminal(c.pane); err != nil || id != terminal || bind(c.pane, s.cwd, s.env) != nil {
			return false
		}
		_, _ = herdr("pane", "release-agent", c.pane, "--source", "ai-harness", "--agent", c.name)
		return true
	}
	return false
}
