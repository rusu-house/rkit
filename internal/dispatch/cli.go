// Package dispatch assigns durable runs to verified Herdr terminals.
package dispatch

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/agent"
	"rkit/internal/args"
	"rkit/internal/config"
	"rkit/internal/core"
	"rkit/internal/origin"
	"rkit/internal/run"
	"slices"
	"strconv"
	"strings"
)

type object = map[string]any
type options = map[string][]string
type bindings = map[string]string

const dispatchOptions = "--role --coordinator-pane --variant --task-class --kind --model --effort --cwd --brief --settings --worktree --worktree-branch --worktree-base --split-pane --split-direction --split-ratio --expected-revision --name-prefix --reserve-summary"

type request struct {
	args.Args
	dir, role, coordinator, cwd, settings, worktree string
	split, direction, ratio                         string
	origin                                          object
	variant                                         int64
}

// CallWorker invokes the worker CLI in a separate process. The caller
// chooses the executable because hooks must not fall back to a PATH lookup.
func CallWorker(exe string, args ...string) (object, error) {
	data, err := exec.Command(exe, append([]string{"worker"}, args...)...).Output()
	if exit, ok := err.(*exec.ExitError); ok {
		return nil, errors.New(cmp.Or(strings.TrimSpace(string(exit.Stderr)), strings.TrimSpace(string(data))))
	}
	if err != nil {
		return nil, err
	}
	value, err := core.DecodeJSON(data)
	if err != nil {
		return nil, fmt.Errorf("rkit worker: %w", err)
	}
	return core.Obj(value), nil
}

func Run(name string, argv []string) int {
	if name == "layout" && len(argv) == 0 {
		fmt.Print(Layout.Help(argv))
		return 0
	}
	if name == "layout" {
		return layout(argv)
	}
	if len(argv) == 0 {
		fmt.Print(Worker.Help(argv))
		return 0
	}
	action := argv[0]
	switch action {
	case "guide":
		return run.Guide(argv[1:])
	case "plan":
		return workerPlan(argv[1:])
	case "exec":
		return execWorker(argv[1:])
	case "wait":
		return wait(argv[1:])
	}
	if action == "reap" && len(argv) == 2 && argv[1] == "--watch" {
		return watchReaper()
	}
	value, code, err := Execute(action, argv[1:])
	if action == "start" && code != 2 {
		SpawnReaper()
	}
	if err != nil {
		reason := core.Sanitize(err.Error(), 1500)
		if code == 1 {
			reason = "Worker operation failed: " + reason
		}
		return fail(code, reason)
	}
	if value != nil {
		return emit(value, false)
	}
	return code
}

// Execute performs one worker operation without emitting CLI output.
func Execute(action string, argv []string) (any, int, error) {
	v, code, err := execute(action, argv)
	if err == nil {
		code = 0
	}
	return v, code, err
}
func execute(action string, argv []string) (any, int, error) {
	topic, ok := Worker.Child(action)
	if !ok {
		return nil, 2, fmt.Errorf("Unknown subcommand: %s", action)
	}
	o, err := topic.Parse(argv)
	if err != nil {
		return nil, 2, err
	}
	if action == "resolve" {
		if len(o.Pos) > 0 {
			return nil, 2, errors.New("resolve does not accept a work record directory")
		}
		variants, err := resolve(o)
		return variants, 2, err
	}
	if action == "follow-up" && o.Has("--pane-prompt") && !o.Has("--wake") {
		return nil, 2, errors.New("--pane-prompt requires --wake")
	}
	if action == "reap" {
		v, err := reap(o.Has("--apply"))
		return v, 2, err
	}
	if len(o.Pos) != 1 {
		return nil, 2, errors.New("Specify one work record directory")
	}
	dir, err := core.Absolute(o.Pos[0])
	if err != nil {
		return nil, 2, err
	}
	if err := topic.CheckRequired(o); err != nil {
		return nil, 2, err
	}
	var result object
	switch action {
	case "start":
		r, err := parse(dir, o)
		if err != nil {
			return nil, 2, err
		}
		return r.assign()
	case "resend":
		result, err = resend(dir, o)
	case "follow-up":
		rev, e := strconv.ParseInt(o.Get("--expected-revision"), 10, 64)
		if e != nil {
			return nil, 2, errors.New("invalid digit found in string")
		}
		result, err = followup(dir, o.Get("--brief"), rev, o.Get("--expected-assignment"), o.Has("--reopen-parent"), o.Has("--wake"), o.Has("--pane-prompt"))
	case "wake-follow-up":
		result, err = wakeFollowup(dir, o.Get("--request-token"), o.Has("--pane-prompt"))
	case "close":
		result, err = closeWorker(dir, o.Get("--reason"))
	}
	return result, 2, err
}
func resolve(o args.Args) ([]object, error) {
	if o.Has("--kind") && o.Get("--kind") == "" {
		return nil, config.Require("")
	}
	if o.Has("--task-class") {
		if o.Has("--profile") || o.Has("--kind") || o.Has("--model") || o.Has("--effort") {
			return nil, errors.New("Measured routing accepts only a role and task class")
		}
		return config.ForTask(o.Get("--role"), o.Get("--task-class"))
	}
	return config.Resolve(o.Get("--role"), o.Get("--profile"), o.Get("--kind"), o.Get("--model"), o.Get("--effort"), true)
}
func parse(dir string, o args.Args) (request, error) {
	r := request{Args: o, dir: dir, role: o.Get("--role"), split: o.Get("--split-pane"), direction: o.Get("--split-direction")}
	if err := r.findCoordinator(); err != nil {
		return r, err
	}
	if o.Has("--split-ratio") {
		n, err := strconv.ParseFloat(o.Get("--split-ratio"), 64)
		if err != nil {
			return r, errors.New("invalid float literal")
		}
		if r.split == "" || !(n > 0 && n < 1) {
			return r, errors.New("--split-ratio requires --split-pane and a value between 0 and 1")
		}
		r.ratio = strconv.FormatFloat(n, 'f', -1, 64)
	}
	if !has(r.direction, "", "right", "down") {
		return r, errors.New("--split-direction must be right or down")
	}
	if r.direction != "" && r.split == "" {
		return r, errors.New("--split-direction requires --split-pane")
	}
	for _, field := range []struct {
		name string
		dest *string
	}{{"--cwd", &r.cwd}, {"--worktree", &r.worktree}, {"--settings", &r.settings}} {
		if s := o.Get(field.name); s != "" {
			p, err := core.Absolute(s)
			if err != nil {
				return r, err
			}
			*field.dest = p
		}
	}
	if r.cwd != "" && r.worktree == "" && !core.IsDir(r.cwd) {
		return r, missingDir(r.cwd)
	}
	n, err := strconv.ParseInt(o.Default("--variant", "0"), 10, 64)
	if err != nil {
		return r, errors.New("invalid digit found in string")
	}
	r.variant = n
	if o.Has("--expected-revision") {
		if _, err := strconv.ParseInt(o.Get("--expected-revision"), 10, 64); err != nil {
			return r, errors.New("invalid digit found in string")
		}
	}
	return r, nil
}
func missingDir(path string) error {
	return fmt.Errorf("Working directory %s missing. Create it or use --worktree.", path)
}
func (r *request) findCoordinator() error {
	explicit := r.Get("--coordinator-pane")
	var err error
	if r.Has("--run-coordinator") {
		s, err := run.Spec(r.dir)
		if err != nil {
			return err
		}
		id, err := origin.RegisteredOrigin(core.Str(core.Obj(s["coordinator"])["session_id"]))
		if err != nil {
			return err
		}
		if id == nil {
			return errors.New("CI coordinator session has no registered terminal")
		}
		r.origin = id
	} else {
		r.origin, err = origin.SessionOrigin()
		if err != nil {
			return err
		}
	}
	if r.origin != nil {
		r.coordinator = core.Str(r.origin["pane_id"])
		if explicit != "" && r.coordinator != explicit {
			return errors.New("Coordinator does not match this session's origin")
		}
		if r.split != "" {
			id, err := origin.CoordinatorIdentity(r.split)
			if err != nil {
				return err
			}
			if id["workspace_id"] != r.origin["workspace_id"] {
				return errors.New("Select a pane in this session's workspace")
			}
		}
		return nil
	}
	if explicit != "" {
		r.coordinator = explicit
		return nil
	}
	s, err := run.Spec(r.dir)
	if err != nil {
		return err
	}
	r.coordinator = core.Str(core.Obj(s["coordinator"])["pane_id"])
	if r.coordinator != "" {
		return nil
	}
	if pane := os.Getenv("HERDR_PANE_ID"); pane != "" {
		id, err := origin.CoordinatorIdentity(pane)
		if err != nil {
			return err
		}
		r.coordinator = core.Str(id["pane_id"])
		return nil
	}
	return errors.New("Pass the exact coordinator pane ID to --coordinator-pane")
}
func (r request) route(spec, status object) (object, error) {
	path := filepath.Join(r.dir, "dispatch-routing.json")
	old := core.Obj(status["worker"])
	saved := core.Obj(old["routing"])
	if core.IsFile(path) {
		v, err := core.Object(path)
		if err != nil {
			return nil, err
		}
		saved = v
	} else if !core.Truth(saved) {
		saved = core.Obj(core.Obj(spec["trigger"])["worker_routing"])
	}
	if r.Has("--task-class") && (r.variant != 0 || r.Has("--kind") || r.Has("--model") || r.Has("--effort") || r.settings != "" || r.Has(channelFlag)) {
		return nil, errors.New("Measured routing conflicts with worker overrides")
	}
	pinned := core.Truth(saved)
	chosen := saved
	if !pinned {
		var err error
		if chosen, err = r.configured(); err != nil {
			return nil, err
		}
	} else if r.conflicts(saved) {
		return nil, errors.New("Worker settings differ from the saved assignment. Create a new session to switch.")
	}
	kind := core.Str(chosen["kind"])
	if _, err := hosts.Require(kind); err != nil {
		return nil, err
	}
	if err := r.applyOverrides(chosen, core.IsFile(path) || core.Truth(old["kind"])); err != nil {
		return nil, err
	}
	if brief := r.Get("--brief"); brief != "" {
		chosen["brief"] = brief
	}
	if _, ok := chosen["hooks_required"]; !ok {
		local := object{}
		if !pinned {
			var err error
			local, err = config.Load()
			if err != nil {
				return nil, err
			}
		}
		chosen["hooks_required"] = agent.Lookup(kind).Ready != "" && (pinned || core.Truth(local["workers"]) || core.Truth(local["orchestrator"]))
	}
	return chosen, nil
}

func (r request) conflicts(saved object) bool {
	if saved["role"] != r.role || r.settings != "" && saved["settings"] != r.settings {
		return true
	}
	for key, opt := range map[string]string{"task_class": "--task-class", "kind": "--kind", "model": "--model", "effort": "--effort"} {
		if r.Has(opt) && saved[key] != r.Get(opt) {
			return true
		}
	}
	return false
}

func (r request) configured() (object, error) {
	variants, err := resolve(r.Args)
	if err != nil {
		return nil, err
	}
	index := r.variant
	if index < 0 {
		index += int64(len(variants))
	}
	if index < 0 || index >= int64(len(variants)) {
		return nil, fmt.Errorf("Role '%s' has %d variants. Invalid --variant %d.", r.role, len(variants), r.variant)
	}
	return variants[index], nil
}

func has(s string, values ...string) bool { return slices.Contains(values, s) }

func emit(v any, pretty bool) int {
	data, err := core.EncodeJSON(v, pretty)
	if err != nil {
		return fail(2, err)
	}
	os.Stdout.Write(data)
	return 0
}

func fail(code int, reason any) int { fmt.Fprintln(os.Stderr, reason); return code }

func minutes(name string, fallback, high int) int {
	n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name)))
	if err != nil {
		return fallback
	}
	return min(high, max(0, n))
}

func count(name string, d, floor int) int {
	n, err := strconv.Atoi(os.Getenv(name))
	if err != nil {
		return d
	}
	return max(n, floor)
}
