// Package run manages work sessions and their inboxes on the shared ledger.
package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	argparser "rkit/internal/args"
	"rkit/internal/core"
	"slices"
	"strconv"
	"strings"
)

type options map[string][]string

func (o options) has(k string) bool { return len(o[k]) > 0 }
func (o options) get(k, defaultValue string) string {
	if o.has(k) {
		return o[k][len(o[k])-1]
	}
	return defaultValue
}
func (o options) text(k string) string { return o.get(k, "") }
func (o options) number(k string, def int64) int64 {
	if !o.has(k) {
		return def
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(o.text(k)), 10, 64)
	return n
}
func (o options) all(k string) []string { return append([]string{}, o[k]...) }

func parse(args []string, s argparser.Topic, needDir bool) (string, options, error) {
	parsed, err := s.Parse(args)
	if err != nil {
		return "", nil, err
	}
	o, paths := options(parsed.Values), parsed.Pos
	var dir string
	if needDir {
		if len(paths) != 1 {
			return "", nil, errors.New("Specify one session directory")
		}
		dir = paths[0]
	} else if len(paths) > 0 {
		return "", nil, errors.New("Unexpected positional arguments")
	}
	if err := s.CheckRequired(parsed); err != nil {
		return "", nil, err
	}
	for _, k := range []string{"--max-attempts", "--lease-seconds", "--older-than-days", "--expected-revision", "--days", "--limit"} {
		if o.has(k) {
			if _, err := strconv.ParseInt(strings.TrimSpace(o.text(k)), 10, 64); err != nil {
				return "", nil, fmt.Errorf("%s requires an integer, got %s", k, o.text(k))
			}
		}
	}
	return dir, o, nil
}

// parseCommand splits "DIR -- COMMAND ...". A leading "--" only marks a
// directory whose name starts with "-".
func parseCommand(args []string, spec argparser.Topic) (string, []string, error) {
	start := 0
	if len(args) > 0 && args[0] == "--" {
		start = 1
	}
	var command []string
	if i := slices.Index(args[start:], "--"); i >= 0 {
		args, command = args[:start+i], args[start+i+1:]
		if len(command) == 0 {
			return "", nil, errors.New("Missing command after --")
		}
	}
	dir, _, err := parse(args, spec, true)
	return dir, command, err
}

func Run(name string, args []string) int {
	var v any
	var err error
	code := 0
	pretty := false
	switch name {
	case "stop-run-guard", "run-lifecycle":
		return readHook(name)
	case "inbox":
		if len(args) == 0 {
			fmt.Print(Inbox.Help(args))
			return 0
		}
		v, err = inbox(args)
		if err != nil {
			fmt.Fprintln(os.Stderr, clean(err.Error()))
			return 2
		}
	case "session":
		cmd := ""
		if len(args) > 0 {
			cmd, args = args[0], args[1:]
		}
		switch cmd {
		case "new":
			return newSession(args)
		case "audit":
			return auditSession(args)
		case "baseline", "verify":
			return verifySession(cmd, args)
		case "done", "cancel":
			return finishSession(cmd, args)
		}
		spec, ok := Session.Child(cmd)
		needDir := spec.Pos != ""
		dir, o, e := parse(args, spec, needDir)
		switch {
		case !ok:
			err = fmt.Errorf("Unknown subcommand: %s", cmd)
		case e != nil:
			err = e
		case cmd == "release-context" && o.has("--reason") == o.has("--pr-url"):
			err = errors.New("Specify either --reason or --pr-url")
		case (cmd == "update" || cmd == "checkpoint") && !slices.Contains(states, o.text("--state")):
			err = fmt.Errorf("--state must be one of %s, got %s", strings.Join(states, ", "), o.text("--state"))
		case cmd == "init" && !slices.Contains([]string{"execution", "coordination"}, o.get("--mode", "execution")):
			err = fmt.Errorf("--mode must be execution or coordination, got %s", o.text("--mode"))
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, name+":", clean(err.Error()))
			return 2
		}
		pretty = cmd == "stats"
		v, code, err = execute(cmd, dir, o)
		if err != nil {
			if cmd == "release-context" {
				fmt.Fprintln(os.Stderr, "Cannot release context:", clean(err.Error()))
				return 2
			}
			fmt.Fprintln(os.Stderr, clean(err.Error()))
			return 1
		}
	default:
		return 2
	}
	if v != nil {
		data, err := core.EncodeJSON(v, pretty)
		if err == nil {
			_, err = os.Stdout.Write(data)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, clean(err.Error()))
			return 1
		}
	}
	return code
}

func execute(cmd, dir string, o options) (v any, code int, err error) {
	switch cmd {
	case "init":
		var created bool
		created, err = sessionInit(dir, o)
		v = object{"created": created, "run_dir": dir}
		if !created {
			code = 3
		}
	case "brief":
		var r object
		if r, err = Spec(dir); err == nil {
			v = Brief(r)
		}
	case "show":
		var data []byte
		data, err = os.ReadFile(filepath.Join(dir, "status.json"))
		if err == nil {
			_, err = os.Stdout.Write(data)
		}
	case "reconcile":
		v, err = Reconcile(dir)
	case "update", "checkpoint", "heartbeat", "set-worker":
		v, err = change(cmd, dir, o)
	case "release-context":
		v, err = release(dir, o)
	case "assess":
		return assess(o)
	case "sweep":
		err = sweep(o)
	case "metrics":
		v, err = metrics(dir, o)
	case "continue":
		code, err = continueChecks(dir, o.all("--check"))
	case "stats":
		v, err = stats(o)
	}
	return
}

// Coordinator shortcuts share update's lease, revision and child checks.
func finishSession(action string, args []string) int {
	spec, _ := Session.Child(action)
	usage := "Usage: rkit session " + action + " DIR TEXT [--expected-revision N]"
	parsed, err := spec.Parse(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if len(parsed.Pos) != 2 || strings.TrimSpace(parsed.Pos[0]) == "" || strings.TrimSpace(parsed.Pos[1]) == "" {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	if os.Getenv("RKIT_RUN_DIR") != "" || os.Getenv("RKIT_ROLE") != "" {
		fmt.Fprintln(os.Stderr, "Send the result to the coordinator.")
		return 2
	}
	state := "completed"
	if action == "cancel" {
		state = "cancelled"
	}
	update := []string{"update", "--state", state, "--actor", "coordinator", "--summary=" + parsed.Pos[1]}
	if parsed.Has("--expected-revision") {
		update = append(update, "--expected-revision="+parsed.Get("--expected-revision"))
	}
	return Run("session", append(update, "--", parsed.Pos[0]))
}

// Keep the on-disk run ID separate from the agent conversation that owns it.
func newSession(args []string) int {
	spec, _ := Session.Child("new")
	const usage = `Usage: rkit session new "GOAL" [--why TEXT] [--acceptance TEXT] [--check COMMAND]`
	parsed, err := spec.Parse(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if len(parsed.Pos) != 1 || strings.TrimSpace(parsed.Pos[0]) == "" {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	dir, err := newTask(parsed.Pos[0], options(parsed.Values))
	if err != nil {
		fmt.Fprintln(os.Stderr, clean(err.Error()))
		return 1
	}
	fmt.Println(dir)
	return 0
}

func createSession(goal string, acceptance, checks []string) (string, error) {
	return newTask(goal, options{"--acceptance": acceptance, "--check": checks, "--trigger-json": {`{"type":"delivery.checks"}`}})
}

func newTask(goal string, supplied options) (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	root, err := filepath.Abs(filepath.Join(core.StateRoot(), "runs", "manual"))
	if err != nil {
		return "", err
	}
	if err := core.PrivateDir(root); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(root, "session-")
	if err != nil {
		return "", err
	}
	o := options{
		"--run-id": {filepath.Base(dir)}, "--kind": {"task"}, "--cwd": {cwd},
		"--objective": {goal}, "--trigger-json": supplied["--trigger-json"], "--acceptance": supplied["--acceptance"], "--check": supplied["--check"],
		"--prove": supplied["--prove"], "--regression": supplied["--regression"], "--equivalent": supplied["--equivalent"], "--session-id": {core.CallerSession()},
	}
	for _, flag := range strings.Fields(TaskOptions) {
		o[flag] = supplied[flag]
	}
	for _, k := range proofKinds {
		o["--check"] = append(o["--check"], o["--"+k]...)
	}
	_, err = sessionInit(dir, o)
	if err != nil {
		// Remove only an empty reservation. Preserve partially written records.
		_ = os.Remove(dir)
		return "", err
	}
	return dir, nil
}
