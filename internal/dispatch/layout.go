package dispatch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"rkit/internal/agent"
	"rkit/internal/args"
	"rkit/internal/config"
	"rkit/internal/core"
	"rkit/internal/origin"
	"rkit/internal/run"
	"strings"
	"time"
	"unicode/utf8"
)

const layoutUsage = "rkit layout task <open|close|check|list>\nrkit layout session bind <session-id>"

var taskID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,26}$`)

func layout(argv []string) int {
	if has("--help", argv...) || has("-h", argv...) {
		fmt.Print(Layout.Help(argv))
		return 0
	}
	if len(argv) == 3 && argv[0] == "session" && argv[1] == "bind" {
		id, err := origin.Bind(argv[2])
		if err != nil {
			return fail(2, err)
		}
		return emit(id, false)
	}
	// Accept options before the action as well as after it.
	taskGroup, _ := Layout.Child("task")
	var values, switches []string
	for _, action := range taskGroup.Children {
		values = append(values, action.Values)
		switches = append(switches, action.Switches)
	}
	parsed, err := args.Parse(argv, strings.Join(values, " "), strings.Join(switches, " "), args.Lenient)
	if err != nil {
		return fail(2, err)
	}
	if len(parsed.Pos) != 2 || parsed.Pos[0] != "task" {
		return fail(2, layoutUsage)
	}
	action := parsed.Pos[1]
	topic, ok := taskGroup.Child(action)
	if !ok {
		return fail(2, layoutUsage)
	}
	if has(action, "open", "check") && os.Getenv("HERDR_ENV") != "1" {
		return fail(2, "Run inside Herdr (HERDR_ENV=1)")
	}
	task := parsed.Get("--task-id")
	if has(action, "open", "close") && !parsed.Has("--task-id") {
		return fail(2, "Missing --task-id")
	}
	switch action {
	case "open":
		if !taskID.MatchString(task) {
			return fail(2, "Task ID must match [a-z0-9-]{1,27}")
		}
		if strings.HasPrefix(task, "adhoc-") {
			return fail(2, "The adhoc- prefix is reserved for manual sessions")
		}
		cwd, err := core.Absolute(parsed.Default("--cwd", "."))
		if err != nil {
			return fail(2, err)
		}
		if !core.IsDir(cwd) {
			return fail(2, "Working directory "+cwd+" does not exist")
		}
		kind := parsed.Get("--agent")
		if kind == "" {
			local, err := config.Load()
			if err != nil {
				return fail(2, err)
			}
			kind = core.Str(config.Orchestrator(local)["agent"])
		}
		if err := topic.CheckRequired(parsed); err != nil {
			return fail(2, err)
		}
		result, err := openTask(task, kind, cwd, parsed)
		if err != nil {
			return fail(1, "Cannot open task: "+err.Error())
		}
		return emit(result, false)
	case "close":
		dir := core.Str(ledger(task)["run_dir"])
		if dir == "" {
			return fail(2, "Task "+task+" has no session record")
		}
		if err := topic.CheckRequired(parsed); err != nil {
			return fail(2, err)
		}
		state := "completed"
		if parsed.Has("--cancel") {
			state = "cancelled"
		}
		updated, err := run.Update(dir, options{"--state": {state}, "--summary": {parsed.Get("--summary")}, "--actor": {"coordinator"}})
		if err != nil {
			return fail(2, err)
		}
		return emit(object{"task_id": task, "run_dir": dir, "state": updated["state"]}, false)
	case "check":
		all := ledgers()
		if parsed.Has("--task-id") {
			data := ledger(task)
			if data == nil {
				return fail(1, "Task "+task+" has no record")
			}
			all = []object{data}
		}
		result := []object{}
		code := 0
		for _, data := range all {
			checked := checkTask(data)
			if !has(core.Str(checked["verdict"]), "継続可能", "終了済み") {
				code = 1
			}
			result = append(result, checked)
		}
		emit(result, true)
		return code
	default:
		result := []object{}
		for _, data := range ledgers() {
			result = append(result, object{"task_id": data["task_id"], "workspace_id": data["workspace_id"], "objective": data["objective"], "run_dir": data["run_dir"]})
		}
		return emit(result, false)
	}
}
func openTask(task, kind, cwd string, o args.Args) (object, error) {
	if err := config.Require(kind); err != nil {
		return nil, err
	}
	guard, err := taskLock(task, 120*time.Second)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	owner, err := origin.SessionOrigin()
	if err != nil {
		return nil, err
	}
	if owner == nil {
		owner, err = origin.LaunchTerminal()
		if err != nil {
			return nil, err
		}
	}
	workspace := core.Str(owner["workspace_id"])
	data := ledger(task)
	created := data == nil
	if created {
		data, err = beginTask(task, workspace, cwd, o)
		if err != nil {
			return nil, err
		}
		if err := saveLedger(data); err != nil {
			return nil, err
		}
	} else if data["workspace_id"] != workspace {
		return nil, errors.New("Task ID belongs to another Space. Resume there.")
	}
	id := core.Obj(data["coordinator"])
	name := "orch-" + task
	if !core.Truth(id["agent"]) {
		if err := startCoordinator(data, name, kind); err != nil {
			return nil, err
		}
		id["agent"] = name
		if err := saveLedger(data); err != nil {
			return nil, err
		}
	}
	dir := core.Str(data["run_dir"])
	if prompt := o.Get("--prompt"); prompt != "" && !core.Truth(data["prompt_sent_at"]) {
		if _, err := herdr("agent", "prompt", name, prompt+"\n\n作業セッション: "+dir+"（目的と完了条件は run.json）。"); err != nil {
			return nil, err
		}
		data["prompt_sent_at"] = core.Timestamp()
		if err := saveLedger(data); err != nil {
			return nil, err
		}
	}
	return object{"task_id": task, "created": created, "ledger": ledgerPath(task), "workspace_id": workspace, "tab_id": id["tab_id"], "coordinator": object{"pane_id": id["pane_id"], "agent": name}, "run_dir": dir}, nil
}
func beginTask(task, workspace, cwd string, o args.Args) (object, error) {
	dir := filepath.Join(core.StateRoot(), "runs/tasks/task-"+task)
	if !utf8.ValidString(dir) {
		return nil, fmt.Errorf("Session path is not valid UTF-8: %s", string([]rune(dir)))
	}
	objective := o.Get("--objective")
	trigger := object{"type": "task-open", "task_id": task}
	_, err := run.Init(dir, options{"--run-id": {"task-" + task}, "--kind": {"task"}, "--objective": {objective}, "--cwd": {cwd}, "--acceptance": o.Values["--acceptance"], "--trigger-json": {core.Compact(trigger)}, "--max-attempts": {"1"}})
	if err != nil {
		return nil, err
	}
	created, err := createTab(workspace, "orchestrator", cwd, bindings{"RKIT_TASK_ID": task})
	if err != nil {
		return nil, err
	}
	id := core.Obj(created["root_pane"])
	tab := core.Str(core.Obj(created["tab"])["tab_id"])
	if core.Str(id["pane_id"]) == "" || tab == "" || id["workspace_id"] != workspace || id["tab_id"] != tab {
		return nil, errors.New("Cannot identify the Space for the task tab")
	}
	data := newLedger(task, id, objective, dir)
	if err := recordTab(data, tab, "orchestrator"); err != nil {
		return nil, err
	}
	err = record(data, "panes", "pane_id", object{"pane_id": id["pane_id"], "tab_id": tab, "purpose": "coordinator"})
	return data, err
}
func startCoordinator(data object, name, kind string) error {
	id := core.Obj(data["coordinator"])
	pane, tab, terminal := core.Str(id["pane_id"]), core.Str(id["tab_id"]), core.Str(id["terminal_id"])
	actual, err := get("pane", pane)
	if err != nil {
		return fmt.Errorf("Cannot verify coordinator pane %s: %w", pane, err)
	}
	if actual["workspace_id"] != data["workspace_id"] || actual["tab_id"] != tab || terminal != "" && actual["terminal_id"] != terminal {
		return fmt.Errorf("Pane %s now uses a different terminal. Check ledger %s.", pane, ledgerPath(core.Str(data["task_id"])))
	}
	running, _ := get("agent", name)
	if len(running) > 0 && running["pane_id"] != pane {
		return fmt.Errorf("Agent name %s is in use by pane %s", name, core.Str(running["pane_id"]))
	}
	if _, err := herdr("tab", "rename", tab, "orchestrator"); err != nil {
		return err
	}
	if len(running) > 0 {
		return nil
	}
	if err := waitShell(pane, 8*time.Second); err != nil {
		return err
	}
	var args []string
	cli := agent.Lookup(kind)
	if cli.Herdr == "" {
		return fmt.Errorf("%s does not support Herdr", kind)
	}
	if cli.PaneArgs != nil {
		args = cli.PaneArgs()
	}
	return startAgent(name, cli.Herdr, pane, args, terminal)
}

func checkTask(data object) object {
	workspace := core.Str(data["workspace_id"])
	var panes, tabs []any
	if p, err := herdr("pane", "list", "--workspace", workspace); err == nil {
		if t, err := herdr("tab", "list", "--workspace", workspace); err == nil {
			panes = core.Array(p["panes"])
			tabs = core.Array(t["tabs"])
		}
	}
	id := core.Obj(data["coordinator"])
	state, actual := lookup(panes, "pane_id", id["pane_id"])
	if state == "present" {
		if core.Truth(id["terminal_id"]) && actual["terminal_id"] != id["terminal_id"] {
			state = "replaced"
		} else if !core.Truth(actual["agent"]) {
			state = "no-agent"
		}
	}
	items := []object{{"what": "coordinator", "id": id["pane_id"], "state": state}}
	for _, raw := range core.Array(data["tabs"]) {
		tab := core.Obj(raw)
		state, actual := lookup(tabs, "tab_id", tab["tab_id"])
		if state == "present" && core.Truth(tab["label"]) && actual["label"] != tab["label"] {
			state = "label-changed"
		}
		items = append(items, object{"what": "tab " + core.Str(tab["role"]), "id": tab["tab_id"], "state": state, "informational": true})
	}
	open := 0
	for _, assignment := range core.Array(data["assignments"]) {
		dir := core.Str(core.Obj(assignment)["run_dir"])
		item := object{"what": "run " + filepath.Base(dir), "id": dir, "state": "unreadable"}
		if s, err := run.Status(dir); err == nil {
			if run.Terminal(s["state"]) {
				item["state"] = "done:" + core.Str(s["state"])
			} else {
				worker := core.Obj(s["worker"])
				observed, pane := lookup(panes, "pane_id", worker["pane_id"])
				if !core.Truth(worker["pane_id"]) {
					observed = "absent"
				}
				if observed == "present" {
					if core.Truth(worker["name"]) && pane["display_agent"] != nil && pane["display_agent"] != "wk:"+core.Str(worker["name"]) {
						observed = "replaced"
					} else if !core.Truth(pane["agent"]) {
						observed = "no-agent"
					}
				}
				item["state"], item["run_state"], item["pane_id"] = observed, s["state"], worker["pane_id"]
			}
		}
		if !strings.HasPrefix(core.Str(item["state"]), "done:") {
			open++
		}
		items = append(items, item)
	}
	finished := false
	if dir := core.Str(data["run_dir"]); dir != "" {
		s, _ := run.Status(dir)
		finished = run.Terminal(s["state"])
	}
	unknown, recover := false, false
	for _, item := range items {
		if item["informational"] != true {
			unknown = unknown || has(core.Str(item["state"]), "unknown", "unreadable")
			recover = recover || has(core.Str(item["state"]), "absent", "replaced", "no-agent")
		}
	}
	verdict := "継続可能"
	switch {
	case unknown:
		verdict = "不明"
	case open == 0 && (finished || state != "present"):
		verdict = "終了済み"
	case recover:
		verdict = "要復旧"
	}
	return object{"task_id": data["task_id"], "verdict": verdict, "items": items}
}
