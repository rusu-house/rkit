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
	if len(argv) >= 2 && argv[0] == "session" && argv[1] == "bind" {
		parsed, err := args.Parse(argv[2:], "", "")
		if err != nil {
			return fail(2, err)
		}
		if len(parsed.Pos) != 1 {
			return fail(2, layoutUsage)
		}
		id, err := origin.Bind(parsed.Pos[0])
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
	parsed, err := args.Parse(argv, strings.Join(values, " "), strings.Join(switches, " "))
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
	if has(action, "open", "close") && !parsed.Has("--task-id") {
		return fail(2, "Missing --task-id")
	}
	required := func() error { return topic.CheckRequired(parsed) }
	switch action {
	case "open":
		return layoutOpen(parsed, required)
	case "close":
		return layoutClose(parsed, required)
	case "check":
		return layoutCheck(parsed)
	default:
		result := []object{}
		for _, data := range ledgers() {
			result = append(result, object{"task_id": data["task_id"], "workspace_id": data["workspace_id"], "objective": data["objective"], "run_dir": data["run_dir"]})
		}
		return emit(result, false)
	}
}

func layoutOpen(o args.Args, required func() error) int {
	task := o.Get("--task-id")
	if !taskID.MatchString(task) {
		return fail(2, "Task ID must match [a-z0-9-]{1,27}")
	}
	if strings.HasPrefix(task, "adhoc-") {
		return fail(2, "The adhoc- prefix is reserved for manual sessions")
	}
	cwd, err := core.Absolute(o.Default("--cwd", "."))
	if err != nil {
		return fail(2, err)
	}
	if !core.IsDir(cwd) {
		return fail(2, "Working directory "+cwd+" does not exist")
	}
	kind := o.Get("--agent")
	if kind == "" {
		local, err := config.Load()
		if err != nil {
			return fail(2, err)
		}
		kind = core.Str(config.Orchestrator(local)["agent"])
	}
	if err := required(); err != nil {
		return fail(2, err)
	}
	result, err := openTask(task, kind, cwd, o)
	if err != nil {
		return fail(1, "Cannot open task: "+err.Error())
	}
	return emit(result, false)
}

func layoutClose(o args.Args, required func() error) int {
	task := o.Get("--task-id")
	dir := core.Str(ledger(task)["run_dir"])
	if dir == "" {
		return fail(2, "Task "+task+" has no session record")
	}
	if err := required(); err != nil {
		return fail(2, err)
	}
	state := "completed"
	if o.Has("--cancel") {
		state = "cancelled"
	}
	updated, err := run.Update(dir, options{"--state": {state}, "--summary": {o.Get("--summary")}, "--actor": {"coordinator"}})
	if err != nil {
		return fail(2, err)
	}
	return emit(object{"task_id": task, "run_dir": dir, "state": updated["state"]}, false)
}

func layoutCheck(o args.Args) int {
	tasks := ledgers()
	if o.Has("--task-id") {
		data := ledger(o.Get("--task-id"))
		if data == nil {
			return fail(1, "Task "+o.Get("--task-id")+" has no record")
		}
		tasks = []object{data}
	}
	result, code := []object{}, 0
	for _, data := range tasks {
		checked := checkTask(data)
		if !has(core.Str(checked["verdict"]), "継続可能", "終了済み") {
			code = 1
		}
		result = append(result, checked)
	}
	emit(result, true)
	return code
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
	} else {
		spec, err := run.Spec(core.Str(data["run_dir"]))
		if err != nil {
			return nil, err
		}
		if err := run.MatchTask(spec, o.Values); err != nil {
			return nil, err
		}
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
		if _, err := herdr("agent", "prompt", name, prompt+"\n\n作業セッション: "+dir+"（依頼内容は run.json）。"); err != nil {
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
	opts := options{"--run-id": {"task-" + task}, "--kind": {"task"}, "--objective": {objective}, "--cwd": {cwd}, "--acceptance": o.Values["--acceptance"], "--trigger-json": {core.Compact(trigger)}, "--max-attempts": {"1"}}
	for _, flag := range strings.Fields(run.TaskOptions) {
		opts[flag] = o.Values[flag]
	}
	_, err := run.Init(dir, opts)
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
	coordinator := paneState(panes, id["pane_id"], func(pane object) bool {
		return !core.Truth(id["terminal_id"]) || pane["terminal_id"] == id["terminal_id"]
	})
	items := []object{{"what": "coordinator", "id": id["pane_id"], "state": coordinator}}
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
		item := checkAssignment(core.Str(core.Obj(assignment)["run_dir"]), panes)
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
	return object{"task_id": data["task_id"], "verdict": taskVerdict(items, open == 0 && (finished || coordinator != "present")), "items": items}
}

func paneState(panes []any, id any, same func(pane object) bool) string {
	state, pane := lookup(panes, "pane_id", id)
	switch {
	case state != "present":
		return state
	case !same(pane):
		return "replaced"
	case !core.Truth(pane["agent"]):
		return "no-agent"
	}
	return state
}

func checkAssignment(dir string, panes []any) object {
	item := object{"what": "run " + filepath.Base(dir), "id": dir, "state": "unreadable"}
	s, err := run.Status(dir)
	if err != nil {
		return item
	}
	if run.Terminal(s["state"]) {
		item["state"] = "done:" + core.Str(s["state"])
		return item
	}
	w := core.Obj(s["worker"])
	state := "absent"
	if core.Truth(w["pane_id"]) {
		state = paneState(panes, w["pane_id"], func(pane object) bool {
			return !core.Truth(w["name"]) || pane["display_agent"] == nil || pane["display_agent"] == "wk:"+core.Str(w["name"])
		})
	}
	item["state"], item["run_state"], item["pane_id"] = state, s["state"], w["pane_id"]
	return item
}

func taskVerdict(items []object, ended bool) string {
	unknown, recover := false, false
	for _, item := range items {
		if item["informational"] != true {
			unknown = unknown || has(core.Str(item["state"]), "unknown", "unreadable")
			recover = recover || has(core.Str(item["state"]), "absent", "replaced", "no-agent")
		}
	}
	switch {
	case unknown:
		return "不明"
	case ended:
		return "終了済み"
	case recover:
		return "要復旧"
	}
	return "継続可能"
}
