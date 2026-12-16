package hooks

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/advisor"
	"rkit/internal/agent"
	"rkit/internal/core"
	"rkit/internal/origin"
	"slices"
	"strings"
	"time"
)

type step struct {
	handler string
	file    string
}

func steps(event object, cwd string) []step {
	bash := event["tool_name"] == "Bash"
	var names []string
	switch event["hook_event_name"] {
	case "SessionStart":
		names = []string{"herdr-mark-pane", "resume-runs", "run-lifecycle"}
	case "UserPromptSubmit":
		names = []string{"run-lifecycle", "capture-correction"}
	case "PreToolUse":
		names = []string{"run-lifecycle"}
		if bash {
			names = []string{"pre-bash-guard", "review-gate", "run-lifecycle", "advisor-hook"}
		}
	case "PostToolUse":
		names = []string{"run-lifecycle"}
		if bash {
			names = append(names, "post-pr-created")
		}
	case "PostToolUseFailure", "PreCompact", "PostCompact":
		names = []string{"run-lifecycle"}
	case "Stop":
		names = []string{"stop-run-guard", "herdr-label-workspace"}
	}
	var all []step
	for _, name := range names {
		if admitted(name, event) {
			all = append(all, step{handler: name})
		}
	}
	if event["hook_event_name"] == "PostToolUse" && slices.Contains([]string{"apply_patch", "Edit", "Write", "MultiEdit"}, core.Str(event["tool_name"])) {
		input := core.Obj(event["tool_input"])
		patch := core.Str(input["command"])
		if patch == "" {
			patch = core.Str(input["patch"])
		}
		add := func(path string, format bool) {
			if !filepath.IsAbs(path) {
				path = filepath.Join(cwd, path)
			}
			handler := "memory-edit"
			if format {
				handler = "post-edit-format"
			}
			all = append(all, step{handler, path})
		}
		matches := patchPath.FindAllStringSubmatch(patch, -1)
		for _, m := range matches {
			// Keep formatting limited to the operations originally supported.
			add(m[2], core.Str(input["command"]) != "" && (m[1] == "Add File" || m[1] == "Update File"))
		}
		if file := core.Str(input["file_path"]); len(matches) == 0 && file != "" {
			add(file, false)
		}
	}
	return all
}

func admitted(handler string, event object) bool {
	_, run := os.LookupEnv("RKIT_RUN_DIR")
	_, launch := os.LookupEnv("RKIT_LAUNCH_TERMINAL")
	role, worker := os.LookupEnv("RKIT_ROLE")
	switch handler {
	case "resume-runs":
		return !run && event["source"] == "resume"
	case "herdr-mark-pane":
		return worker || launch
	case "run-lifecycle", "stop-run-guard":
		return run
	case "herdr-label-workspace":
		return launch || run || origin.SessionIsRegistered(core.Str(event["session_id"]))
	case "advisor-hook":
		return advisor.Relays(event, role)
	}
	return true
}

func (s step) invoke(exe, cwd string, args []string, event object) (int, string, string, error) {
	seconds := 65
	switch s.handler {
	case "resume-runs", "post-pr-created":
		seconds = 180
	case "advisor-hook":
		seconds = 270
	case "post-edit-format":
		seconds = 30
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(seconds)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, s.handler)
	cmd.WaitDelay = time.Second
	cmd.Dir = cwd
	cmd.Env = append(cmd.Environ(), "RKIT_HOOK_AGENT="+agent.Codex, "RKIT_PROJECT_DIR="+cwd)
	if id := core.Str(event["session_id"]); id != "" {
		cmd.Env = append(cmd.Env, "RKIT_CALLER_SESSION="+id)
	}
	if len(args) > 0 && os.Getenv("RKIT_CONFIG") == "" {
		cmd.Env = append(cmd.Env, "RKIT_CONFIG="+args[0])
	}
	switch s.handler {
	case "resume-runs":
		cmd.Args = append(cmd.Args, "--session-start")
	case "advisor-hook":
		cmd.Env = append(cmd.Env, "RKIT_ADVISOR_TIMEOUT=240")
	case "pre-bash-guard":
		cmd.Args = append(cmd.Args, "--allow-delete")
	}
	if s.file != "" {
		event = object{"cwd": core.Str(event["cwd"]), "session_id": event["session_id"], "turn_id": event["turn_id"], "tool_input": object{"file_path": s.file}}
	}
	data, err := core.EncodeJSON(event, false)
	if err != nil {
		return 0, "", "", err
	}
	cmd.Stdin = bytes.NewReader(bytes.TrimSuffix(data, []byte("\n")))
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err = cmd.Run()
	if ctx.Err() != nil {
		return 0, "", "", fmt.Errorf("%s timed out", exe)
	}
	if cmd.ProcessState == nil {
		return 0, "", "", err
	}
	return cmd.ProcessState.ExitCode(), out.String(), stderr.String(), nil
}

func additionalContext(output string) string {
	value, err := core.DecodeJSON([]byte(output))
	if err != nil {
		return strings.TrimSpace(output)
	}
	context := core.Str(core.Obj(core.Obj(value)["hookSpecificOutput"])["additionalContext"])
	if context == "" {
		context = core.Str(core.Obj(value)["systemMessage"])
	}
	return context
}

// serial runs every handler for one event in order. A refusal stops the rest.
func serial(exe string, args []string, event object) ([]string, string, error) {
	cwd := core.Str(event["cwd"])
	if cwd == "" {
		dir, err := os.Getwd()
		if err != nil {
			return nil, "", err
		}
		cwd = dir
	}
	run, assigned := os.LookupEnv("RKIT_RUN_DIR")
	pre := event["hook_event_name"] == "PreToolUse"
	inbox := pre && assigned && inboxCommand(event, run, exe)
	if pre && os.Getenv("RKIT_ROLE") == "ci-manager" && !inbox && !ciAllowed(event, run) {
		return nil, ciRefusal, nil
	}
	contexts := registerTerminal(event)
	for _, s := range steps(event, cwd) {
		if s.file != "" {
			lines, err := s.edited(exe, cwd, args, event)
			if err != nil {
				return nil, "", err
			}
			for _, line := range lines {
				if !slices.Contains(contexts, line) {
					contexts = append(contexts, line)
				}
			}
			continue
		}
		code, out, stderr, err := s.invoke(exe, cwd, args, event)
		switch {
		case err != nil:
			return nil, "", err
		case code == 2:
			return nil, cmp.Or(stderr, out), errBlocked
		case code != 0 && pre:
			return nil, fmt.Sprintf("Required guard %s failed: %s", s.handler, clipTail(stderr, 500)), nil
		case code != 0:
			contexts = append(contexts, fmt.Sprintf("Harness hook %s failed: %s", s.handler, clipTail(stderr, 500)))
			continue
		}
		fmt.Fprint(os.Stderr, stderr)
		if extra := additionalContext(out); extra != "" {
			contexts = append(contexts, extra)
		}
	}
	if inbox {
		return nil, "Harness inbox command must be handled by the lifecycle hook", nil
	}
	if event["hook_event_name"] == "PostToolUseFailure" && event["tool_name"] == "Bash" {
		contexts = append(contexts, failureMemory(event)...)
	}
	return append(contexts, guidance(event)...), "", nil
}

func registerTerminal(event object) []string {
	_, worker := os.LookupEnv("RKIT_ROLE")
	launch, ok := os.LookupEnv("RKIT_LAUNCH_TERMINAL")
	if !ok || worker || event["hook_event_name"] != "SessionStart" {
		return nil
	}
	if err := origin.RegisterLaunch(core.Str(event["session_id"]), launch); err != nil {
		return []string{err.Error()}
	}
	return nil
}

// edited returns advice for one changed file. A failed formatter is ignored,
// because the edit itself has already succeeded.
func (s step) edited(exe, cwd string, args []string, event object) ([]string, error) {
	if s.handler == "memory-edit" {
		return memoryContext(event, s.file, ""), nil
	}
	code, out, _, err := s.invoke(exe, cwd, args, event)
	if err != nil || code != 0 {
		return nil, err
	}
	return editContexts(out), nil
}

var errBlocked = errors.New("blocked")

func eventError(data []byte, err error) error {
	var invalid *json.SyntaxError
	if errors.As(err, &invalid) && strings.Contains(err.Error(), "literal") {
		n := min(len(data), int(invalid.Offset))
		line := bytes.Count(data[:n], []byte("\n")) + 1
		column := n - bytes.LastIndexByte(data[:n], '\n') - 1
		return fmt.Errorf("expected ident at line %d column %d", line, column)
	}
	return err
}
func codex(args []string) int {
	broken := func(err error) int {
		fmt.Fprintln(os.Stderr, "Codex hook failed:", osReason(err))
		return 2
	}
	exe, err := os.Executable()
	if err != nil {
		return broken(err)
	}
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		return broken(err)
	}
	if len(data) == 0 {
		data = []byte("{}")
	}
	raw, err := core.DecodeJSON(data)
	if err != nil {
		return broken(eventError(data, err))
	}
	event := core.Obj(raw)
	name := core.Str(event["hook_event_name"])
	if err := normalize(event); err != nil {
		return broken(err)
	}
	var contexts []string
	var block string
	if dir := os.Getenv("RKIT_PROBE_DIR"); dir != "" {
		block, err = recordProbe(dir, name, exe, event)
	} else {
		contexts, block, err = serial(exe, args, event)
	}
	if err == errBlocked || block != "" {
		fmt.Fprintln(os.Stderr, block)
		return 2
	}
	if err != nil {
		return broken(err)
	}
	if len(contexts) > 0 {
		msg := strings.Join(contexts, "\n")
		result := object{"hookSpecificOutput": object{"hookEventName": name, "additionalContext": msg}}
		if name == "PostCompact" || name == "Stop" {
			result = object{"systemMessage": msg}
		}
		encoded, _ := core.EncodeJSON(result, false)
		os.Stdout.Write(encoded)
	}
	return 0
}
