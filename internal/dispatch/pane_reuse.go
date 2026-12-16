package dispatch

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"rkit/internal/core"
	"rkit/internal/run"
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
			if core.Truth(p["agent"]) && p["pane_id"] != r.coordinator {
				panes[core.Str(p["pane_id"])] = p
			}
		}
	}
	if len(panes) < count("RKIT_WORKER_SLOTS", 3, 1) {
		return "", ""
	}
	dirs := statusDirs(filepath.Dir(r.dir))
	claimed := map[string]bool{}
	var released []candidate
	for _, dir := range dirs {
		st, err := run.Status(dir)
		if err != nil {
			continue
		}
		w := core.Obj(st["worker"])
		id, name := core.Str(w["pane_id"]), core.Str(w["name"])
		p := panes[id]
		if p == nil {
			continue
		}
		if !run.Terminal(st["state"]) {
			claimed[id] = true
			continue
		}
		if run.ContextReleased(st) && core.IsFile(filepath.Join(dir, "report.md")) && has(core.Str(p["agent_status"]), "idle", "done") && has(core.Str(w["coordinator_pane"]), "", r.coordinator) && (name == "" || p["display_agent"] == nil || p["display_agent"] == "wk:"+name) {
			released = append(released, candidate{core.Str(st["updated_at"]), id, name})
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
			return c.pane, core.Str(panes[c.pane]["tab_id"])
		}
		break
	}
	return "", ""
}
func (c candidate) reuse(dirs []string, coordinator string, s seat) bool {
	var before object
	var dir string
	for _, path := range dirs {
		st, err := run.Status(path)
		if err != nil {
			return false
		}
		w := core.Obj(st["worker"])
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
		now, err := run.Status(dir)
		for _, k := range []string{"coordinator_seen", "stalled"} {
			delete(now, k)
			delete(before, k)
		}
		return err == nil && reflect.DeepEqual(now, before)
	}
	if !unchanged() {
		return false
	}
	w := core.Obj(before["worker"])
	terminal := recordedTerminal(w)
	if terminal == "" || w["coordinator_pane"] != coordinator {
		return false
	}
	if observed, err := validateTerminal(w); err != nil || observed != terminal {
		return false
	}
	a, err := get("agent", c.name)
	if err != nil || a["name"] != c.name || a["pane_id"] != c.pane || a["terminal_id"] != terminal || !has(core.Str(a["agent_status"]), "idle", "done") {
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
		_, _ = herdr("pane", "release-agent", c.pane, "--source", "rkit", "--agent", c.name)
		return true
	}
	return false
}
