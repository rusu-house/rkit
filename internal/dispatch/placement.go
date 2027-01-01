package dispatch

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"rkit/internal/agent"
	"rkit/internal/config"
	"rkit/internal/core"
	"rkit/internal/origin"
	"rkit/internal/run"
	"rkit/internal/shell"
	"rkit/internal/worker"
	"slices"
	"strings"
	"time"
)

func assetRoot() string {
	if root, ok := os.LookupEnv("RKIT_ROOT"); ok {
		return root
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "."
	}
	for p := cwd; ; p = filepath.Dir(p) {
		if core.IsFile(filepath.Join(p, config.Registry)) {
			return p
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	return cwd
}

func workerEnv(dir string, w object, attempt int64) (bindings, error) {
	env := bindings{"RKIT_LAYOUT": mode(), "RKIT_RUN_DIR": dir, "RKIT_ROLE": core.Str(w["role"]), "RKIT_WORKER_ID": core.Str(w["name"]), "RKIT_ASSIGNMENT_ID": core.Str(w["assignment_id"]), "RKIT_ATTEMPT": fmt.Sprint(attempt), "RKIT_ROOT": assetRoot()}
	path, err := config.Path()
	if err != nil {
		return nil, err
	}
	if path != "" {
		env["RKIT_CONFIG"] = path
	}
	extra, err := worker.PaneEnv(core.Str(w["kind"]), w["private_review_copy"] == true || core.Truth(w["worktree"]))
	maps.Copy(env, extra)
	return env, err
}

func bind(pane, cwd string, env bindings) error {
	if !core.IsDir(cwd) {
		return fmt.Errorf("Working directory not found: %s", cwd)
	}
	var line strings.Builder
	fmt.Fprintf(&line, "cd %s && ", shell.Quote(cwd))
	for _, key := range agent.SandboxKeys() {
		if _, ok := env[key]; !ok {
			fmt.Fprintf(&line, "unset %s; ", key)
		}
	}
	for _, key := range core.SortedKeys(env) {
		fmt.Fprintf(&line, "export %s=%s; ", key, shell.Quote(env[key]))
	}
	line.WriteString("clear")
	if _, err := herdr("pane", "run", pane, line.String()); err != nil {
		return err
	}
	return waitShell(pane, 8*time.Second)
}

type seat struct {
	cwd string
	env bindings
}

func (s seat) split(pane, direction, ratio string) (string, error) {
	if direction == "" {
		direction = "right"
	}
	args := []string{"pane", "split", pane, "--direction", direction}
	if ratio != "" {
		args = append(args, "--ratio", ratio)
	}
	args = append(args, "--cwd", s.cwd)
	res, err := herdr(append(args, envArgs(s.env)...)...)
	if err != nil {
		return "", err
	}
	id := core.Str(core.At(res, "pane", "pane_id"))
	if id == "" {
		return "", errors.New("Pane split returned no pane ID")
	}
	return id, nil
}

func geometry(anchor string, ids []string, layout object) (string, string) {
	rects := map[string]object{}
	for _, v := range core.Array(layout["panes"]) {
		p := core.Obj(v)
		rects[core.Str(p["pane_id"])] = core.Obj(p["rect"])
	}
	edge := func(id, k string) int64 { return core.Int(rects[id][k], 0) }
	if !slices.Contains(ids, anchor) {
		anchor = ids[0]
		for _, id := range ids[1:] {
			if edge(id, "y") < edge(anchor, "y") || edge(id, "y") == edge(anchor, "y") && edge(id, "x") < edge(anchor, "x") {
				anchor = id
			}
		}
	}
	target := ""
	area := func(id string) int64 { return edge(id, "width") * edge(id, "height") }
	for _, id := range ids {
		if id != anchor && (target == "" || area(id) > area(target)) {
			target = id
		}
	}
	if target == "" {
		return anchor, "right"
	}
	var root object
	for _, v := range core.Array(layout["splits"]) {
		split := core.Obj(v)
		if root == nil {
			root = split
		}
		if strings.HasSuffix(core.Str(split["id"]), "_root") {
			root = split
			break
		}
	}
	down := root["direction"] == "down"
	if !down && root["direction"] != "right" && edge(anchor, "width") != 0 && edge(target, "width") != 0 {
		overlap := func(axis, size string) int64 {
			a, b := edge(anchor, axis), edge(target, axis)
			return min(a+edge(anchor, size), b+edge(target, size)) - max(a, b)
		}
		down = overlap("x", "width") > overlap("y", "height")
	}
	if down {
		return target, "right"
	}
	return target, "down"
}

type tab struct {
	id, anchor string
	occupied   int // Includes panes that are not eligible for reuse or splitting.
	eligible   []object
}

func panesByTab(rows []any) map[string][]object {
	grouped := make(map[string][]object)
	for _, row := range rows {
		pane := core.Obj(row)
		if id, ok := pane["tab_id"].(string); ok {
			grouped[id] = append(grouped[id], pane)
		}
	}
	return grouped
}

func (r request) existingTab(s seat, tabs []tab) (string, string, error) {
	if pane, id := r.recycle(s, tabs); pane != "" {
		return pane, id, nil
	}
	for _, t := range tabs {
		if len(t.eligible) > 0 && t.occupied < count("RKIT_TAB_PANES", 3, 2) {
			pane, err := s.splitTab(t)
			return pane, t.id, err
		}
	}
	return "", "", nil
}

func (s seat) splitTab(t tab) (string, error) {
	var ids []string
	for _, p := range t.eligible {
		if id := core.Str(p["pane_id"]); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return "", errors.New("Cannot split a tab with no panes")
	}
	row, err := herdr("pane", "layout", "--pane", ids[0])
	if err != nil {
		return "", err
	}
	id, direction := geometry(t.anchor, ids, core.Obj(row["layout"]))
	return s.split(id, direction, "")
}

func (r request) column(s seat) (string, error) {
	if r.split != "" {
		return s.split(r.split, r.direction, r.ratio)
	}
	p, err := get("pane", r.coordinator)
	if err != nil {
		return "", err
	}
	space, first := core.Str(p["workspace_id"]), core.Str(p["tab_id"])
	if space == "" || first == "" {
		return s.split(r.coordinator, "right", "")
	}
	panes, err := herdr("pane", "list", "--workspace", space)
	if err != nil {
		return "", err
	}
	rows, err := herdr("tab", "list", "--workspace", space)
	if err != nil {
		return "", err
	}
	byTab := panesByTab(core.Array(panes["panes"]))
	own := byTab[first]
	if !slices.ContainsFunc(own, func(p object) bool { return p["pane_id"] == r.coordinator }) {
		own = append([]object{{"pane_id": r.coordinator, "tab_id": first}}, own...)
	}
	tabs := []tab{{id: first, anchor: r.coordinator, occupied: len(own), eligible: own}}
	for _, row := range core.Array(rows["tabs"]) {
		t := core.Obj(row)
		if t["label"] == "workers" && t["tab_id"] != first {
			id := core.Str(t["tab_id"])
			group := byTab[id]
			tabs = append(tabs, tab{id: id, occupied: len(group), eligible: group})
		}
	}
	if pane, _, err := r.existingTab(s, tabs); pane != "" || err != nil {
		return pane, err
	}
	created, err := createTab(space, "workers", s.cwd, s.env)
	if id := core.Str(core.At(created, "root_pane", "pane_id")); id != "" && err == nil {
		return id, nil
	}
	return s.splitTab(tabs[0])
}

func (r request) shared(s seat, space, label string, data object) (string, string, error) {
	rows, err := herdr("tab", "list", "--workspace", space)
	if err != nil {
		return "", "", err
	}
	live, err := herdr("pane", "list", "--workspace", space)
	if err != nil {
		return "", "", err
	}
	byTab := panesByTab(core.Array(live["panes"]))
	var tabs []tab
	for _, v := range core.Array(data["tabs"]) {
		saved := core.Obj(v)
		id := core.Str(saved["tab_id"])
		_, actual := lookup(core.Array(rows["tabs"]), "tab_id", id)
		if saved["role"] != label || actual["label"] != label {
			continue
		}
		t := tab{id: id, occupied: len(byTab[id])}
		for _, p := range byTab[id] {
			_, recorded := lookup(core.Array(data["panes"]), "pane_id", p["pane_id"])
			if recorded["purpose"] == "worker" && recorded["tab_id"] == id && (!core.Truth(recorded["terminal_id"]) || recorded["terminal_id"] == p["terminal_id"]) {
				t.eligible = append(t.eligible, p)
			}
		}
		tabs = append(tabs, t)
	}
	return r.existingTab(s, tabs)
}

func (r request) roles(s seat) (string, error) {
	id, err := origin.CoordinatorIdentity(r.coordinator)
	if err != nil {
		return "", err
	}
	task, err := ensureLedger(id)
	if err != nil {
		return "", err
	}
	guard, err := taskLock(task, 30*time.Second)
	if err != nil {
		return "", err
	}
	defer guard.Close()
	data := ledger(task)
	if data == nil {
		return "", fmt.Errorf("Cannot read task ledger %s", task)
	}
	label := "imp-worker"
	if r.role == "reviewer" {
		label = "review-worker"
	}
	space := core.Str(id["workspace_id"])
	var pane, tabID string
	if mode() == "roles" {
		pane, tabID, err = r.shared(s, space, label, data)
		if err != nil {
			return "", err
		}
	}
	if pane == "" {
		created, err := createTab(space, label, s.cwd, s.env)
		if err != nil {
			return "", err
		}
		pane, tabID = core.Str(core.At(created, "root_pane", "pane_id")), core.Str(core.At(created, "tab", "tab_id"))
		if pane == "" || tabID == "" {
			return "", errors.New("Tab creation did not return both tab and pane IDs")
		}
		if err := recordTab(data, tabID, label); err != nil {
			return "", err
		}
	}
	terminal, _ := paneTerminal(pane)
	if err := record(data, "panes", "pane_id", object{"pane_id": pane, "tab_id": tabID, "purpose": "worker", "role": label, "run_dir": r.dir, "terminal_id": terminal}); err != nil {
		return "", err
	}
	if err := record(data, "assignments", "run_dir", object{"run_dir": r.dir, "role": r.role, "pane_id": pane}); err != nil {
		return "", err
	}
	return pane, saveLedger(data)
}

func (r request) checkWorkspace(pane, mismatch string) error {
	if r.origin == nil {
		return nil
	}
	id, err := origin.CoordinatorIdentity(pane)
	if err != nil {
		return err
	}
	if id["workspace_id"] != r.origin["workspace_id"] {
		return errors.New(mismatch)
	}
	return nil
}

// Re-read both panes while holding the placement lock. Either can change
// after the request is parsed and before the worker is reserved.
func (r request) checkPlacement() error {
	if r.origin == nil {
		return nil
	}
	id, err := origin.CoordinatorIdentity(r.coordinator)
	if err != nil {
		return err
	}
	if !origin.SameTerminal(id, r.origin) || id["workspace_id"] != r.origin["workspace_id"] {
		return errors.New("Session terminal changed before worker placement")
	}
	if r.split != "" {
		return r.checkWorkspace(r.split, "Split target moved to another workspace")
	}
	return nil
}

func (r request) place(repo string, w object, env bindings) error {
	s := seat{core.Str(w["cwd"]), env}
	useTabs := mode() != "column" && r.split == ""
	recordPane := func(id string) error {
		w["pane_id"], w["dispatch_phase"] = id, "pane-created"
		return run.SetWorker(r.dir, w)
	}
	if r.worktree != "" {
		branch := cmp.Or(r.Get("--worktree-branch"), "wk/"+r.role+"-"+core.Str(w["assignment_id"])[:8])
		base := r.Get("--worktree-base")
		if r.origin == nil && !useTabs && r.split == "" {
			pane, err := openWorktree(repo, r.worktree, branch, base)
			if err != nil {
				return err
			}
			if err := recordPane(pane); err != nil {
				return err
			}
			return bind(pane, s.cwd, env)
		}
		if err := ensureWorktree(repo, r.worktree, branch, base); err != nil {
			return err
		}
	}
	guard, err := lock(run.PanesLockPath(r.dir), 10*time.Second)
	if err != nil {
		return fmt.Errorf("dispatch already claimed: .panes.lock: %w", err)
	}
	defer guard.Close()
	if err := r.checkPlacement(); err != nil {
		return err
	}
	var pane string
	if useTabs {
		pane, err = r.roles(s)
	} else {
		pane, err = r.column(s)
	}
	if err != nil {
		return err
	}
	if err := recordPane(pane); err != nil {
		return err
	}
	if err := r.checkWorkspace(pane, "Worker must start in the session's original workspace"); err != nil {
		return err
	}
	guard.Close()
	return waitShell(pane, 8*time.Second)
}
