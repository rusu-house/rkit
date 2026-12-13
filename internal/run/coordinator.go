package run

import (
	"ai-harness/internal/adapter"
	"ai-harness/internal/config"
	"ai-harness/internal/core"
	"ai-harness/internal/origin"
	"fmt"
	"os"
	"path/filepath"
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

func pending(dir string, s obj) pendingRun {
	n := Inspect(s)
	return pendingRun{dir, str(object(s["worker"])["name"]), str(s["state"]), str(s["summary"]), s["revision"], len(array(s["inbox_messages"])), n.Active, n.Open || n.News}
}

func unsettled(sessions []string) []pendingRun {
	var found []pendingRun
	var parents []string
	for _, dir := range runDirs(core.StateRoot()) {
		s, err := status(dir)
		if err != nil {
			continue
		}
		w := object(s["worker"])
		if w["role"] == "ci-manager" || !slices.Contains(sessions, str(w["coordinator_session"])) {
			continue
		}
		r, _ := readRun(dir)
		if p := str(r["parent_run_dir"]); p != "" && !slices.Contains(parents, p) {
			parents = append(parents, p)
		}
		item := pending(dir, s)
		if item.active || item.open {
			found = append(found, item)
		}
	}
	for _, p := range parents {
		s, err := status(p)
		if err == nil && !Terminal(s["state"]) && ChildrenSettled(s) {
			found = append(found, pendingRun{dir: p, worker: "parent run", state: str(s["state"]), summary: "every child has settled and the parent is not closed", revision: s["revision"], open: true})
		}
	}
	return found
}

func coordinatorStop(data obj) int {
	mode := config.CoordinatorStop.Mode()
	if mode == "off" || os.Getenv("HERDR_ENV") != "1" && !origin.HasSessionBinding() {
		return 0
	}
	var sessions []string
	for _, id := range append([]string{str(data["session_id"]), core.CallerSession()}, adapter.Sessions()...) {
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
	key := digest(strings.Join(marks, "\n"))
	root := core.StateRoot()
	path := filepath.Join(root, "coordinator-stops", digest(sessions[0])[:16]+".json")
	old, _ := core.Object(path)
	counts := obj{"session": sessions[0], "running": running, "open": open}
	oldMode := str(old["mode"])
	if oldMode == "" {
		oldMode = "on"
	}
	if old["key"] == key && oldMode == mode {
		if old["left"] != true && mode == "on" && core.AtomicJSON(path, obj{"key": key, "mode": mode, "left": true}) == nil {
			_ = core.AppendEvent(root, "coordinator.left", "hook", counts, 0600)
		}
		return 0
	}
	if core.AtomicJSON(path, obj{"key": key, "mode": mode}) != nil {
		return 0
	}
	if mode == "on" {
		_ = core.AppendEvent(root, "coordinator.held", "hook", counts, 0600)
	}
	fired("coordinator-stop", "unsettled-workers", fmt.Sprintf("%d running, %d waiting", running, open), mode)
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
	fmt.Fprintf(os.Stderr, "Run `%s worker wait` in the foreground (timeout 600000 ms). Handle reports and questions. On no-runs, pass the directories above.\n", quote(executable()))
	fmt.Fprintln(os.Stderr, "If only the user can decide, state the blocker and your recommendation, then stop again.")
	return 2
}
