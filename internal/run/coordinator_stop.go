package run

import (
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/agent"
	"rkit/internal/config"
	"rkit/internal/core"
	"rkit/internal/shell"
	"slices"
	"sort"
	"strings"
)

type pendingRun struct {
	dir, worker, state, summary string
	revision                    any
	messages                    int
	active, open                bool
}

func pending(dir string, s object) pendingRun {
	n := Inspect(s)
	return pendingRun{dir, core.Str(core.Obj(s["worker"])["name"]), core.Str(s["state"]), core.Str(s["summary"]), s["revision"], len(core.Array(s["inbox_messages"])), n.Active, n.Open || n.News}
}

func unsettled(sessions []string) []pendingRun {
	var found []pendingRun
	var parents []string
	for _, dir := range runDirs(core.StateRoot()) {
		s, err := Status(dir)
		if err != nil {
			continue
		}
		w := core.Obj(s["worker"])
		if w["role"] == "ci-manager" || !slices.Contains(sessions, core.Str(w["coordinator_session"])) {
			continue
		}
		r, _ := Spec(dir)
		if p := core.Str(r["parent_run_dir"]); p != "" && !slices.Contains(parents, p) {
			parents = append(parents, p)
		}
		item := pending(dir, s)
		if item.active || item.open {
			found = append(found, item)
		}
	}
	for _, p := range parents {
		s, err := Status(p)
		if err == nil && !Terminal(s["state"]) && ChildrenSettled(s) {
			found = append(found, pendingRun{dir: p, worker: "parent task", state: core.Str(s["state"]), summary: "every child has settled and the parent is not closed", revision: s["revision"], open: true})
		}
	}
	return found
}

func coordinatorStop(data object) int {
	mode := config.CoordinatorStop.Mode()
	if mode == "off" {
		return 0
	}
	var sessions []string
	for _, id := range append([]string{core.Str(data["session_id"]), core.CallerSession()}, agent.Sessions()...) {
		if id != "" && !slices.Contains(sessions, id) {
			sessions = append(sessions, id)
		}
	}
	if len(sessions) == 0 {
		return 0
	}
	items := unsettled(sessions)
	if len(items) == 0 {
		return 0
	}
	running, open := 0, 0
	var marks []string
	for _, item := range items {
		if item.active {
			running++
		}
		if item.open {
			open++
		}
		marks = append(marks, fmt.Sprintf("%s@%v@%d", item.dir, item.revision, item.messages))
	}
	sort.Strings(marks)
	key := core.Digest(strings.Join(marks, "\n"))
	root := core.StateRoot()
	path := filepath.Join(root, "coordinator-stops", core.Digest(sessions[0])[:16]+".json")
	old, _ := core.Object(path)
	counts := object{"session": sessions[0], "running": running, "open": open}
	oldMode := core.Str(old["mode"])
	if oldMode == "" {
		oldMode = "on"
	}
	if old["key"] == key && oldMode == mode {
		if old["left"] != true && mode == "on" && core.AtomicJSON(path, object{"key": key, "mode": mode, "left": true}) == nil {
			_ = core.AppendEvent(root, "coordinator.left", "hook", counts, 0600)
		}
		return 0
	}
	if core.AtomicJSON(path, object{"key": key, "mode": mode}) != nil {
		return 0
	}
	if mode == "on" {
		_ = core.AppendEvent(root, "coordinator.held", "hook", counts, 0600)
	}
	core.ComponentFired("coordinator-stop", "unsettled-workers", fmt.Sprintf("%d running, %d waiting", running, open), mode)
	if mode == "shadow" {
		return 0
	}
	fmt.Fprintf(os.Stderr, "Workers pending: %d running, %d awaiting your response.\n", running, open)
	for _, item := range items[:min(5, len(items))] {
		fmt.Fprintf(os.Stderr, "- %s [%s] %s: %s\n", item.worker, item.state, item.dir, item.summary)
	}
	if len(items) > 5 {
		fmt.Fprintf(os.Stderr, "- and %d more\n", len(items)-5)
	}
	fmt.Fprintf(os.Stderr, "Run `%s worker wait` in the foreground (timeout 600000 ms). Handle reports and questions. On no-runs, pass the directories above.\n", shell.Quote(core.Executable()))
	fmt.Fprintln(os.Stderr, "If only the user can decide, state the blocker and your recommendation, then stop again.")
	return 2
}
