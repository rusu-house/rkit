package pr

import (
	"ai-harness/internal/agents"
	"ai-harness/internal/core"
	"ai-harness/internal/origin"
	"ai-harness/internal/run"
	"ai-harness/internal/worker"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type options = map[string][]string

const claimed = "dispatch already claimed"

var pullInOutput = regexp.MustCompile("https://github\\.com/([^\\s/]+)/([^\\s/]+)/pull/([0-9]+)")
var updated = regexp.MustCompile("(?m)^\\s*[+*]?\\s*(?:\\[new branch\\]|[0-9a-f]+\\.\\.\\.?[0-9a-f]+)\\s+\\S+\\s+->\\s+\\S+")

func self(name string) string {
	exe, _ := os.Executable()
	return worker.Quote(fallback(exe, "rkit")) + " " + name
}
func callDispatch(args ...string) (object, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	b, err := exec.Command(exe, append([]string{"dispatch-worker"}, args...)...).Output()
	if err != nil {
		if failure, ok := err.(*exec.ExitError); ok {
			return nil, errors.New(fallback(strings.TrimSpace(string(failure.Stderr)), strings.TrimSpace(string(b))))
		}
		return nil, err
	}
	value, err := core.DecodeJSON(b)
	if err != nil {
		return nil, fmt.Errorf("dispatch-worker: %w", err)
	}
	return obj(value), nil
}
func launchWorker(dir, pr, pane string, revision int64) (object, error) {
	if pane == "" {
		return nil, errors.New("Cannot verify the originating terminal. Automatic dispatch skipped.")
	}
	argv := []string{"dispatch", dir, "--role", "ci-manager", "--name-prefix", "ci_pr_" + pr}
	if revision >= 0 {
		argv = append(argv, "--expected-revision", fmt.Sprint(revision))
	}
	record, err := spec(dir)
	if err != nil {
		return nil, err
	}
	session := str(at(record, "coordinator", "session_id"))
	routed, known := at(record, "trigger", "session_origin").(bool)
	if !known {
		routed = session != "" && origin.SessionIsRegistered(session)
	}
	if routed {
		argv = append(argv, "--run-coordinator")
	} else {
		argv = append(argv, "--coordinator-pane", pane)
	}
	return callDispatch(argv...)
}
func startWorker(dir, pr, pane, verb string, revision int64) string {
	record, _ := spec(dir)
	name := "pr-watch"
	var err error
	if at(record, "trigger", "native_watch") == true {
		err = spawn("pr-watch", "supervise", dir, pane)
	} else {
		var worker object
		worker, err = launchWorker(dir, pr, pane, revision)
		name = str(worker["name"])
	}
	if err == nil {
		return fmt.Sprintf("CI monitor %s %s. Durable state: %s. The session that opened the PR owns it until it is ready to merge; when the monitor reports, follow the pr skill.", name, verb, dir)
	}
	if strings.Contains(err.Error(), claimed) {
		return "CI worker dispatch is already in progress. Durable state: " + dir
	}
	current, _ := status(dir)
	phase := str(at(current, "worker", "dispatch_phase"))
	if phase == "pane-created" || phase == "started" {
		if lock, e := core.Lock(filepath.Join(dir, ".state.lock"), true); e == nil {
			_ = core.AppendEvent(dir, "worker.dispatch_interrupted", "hook", object{"state": current["state"], "dispatch_phase": phase, "error": core.Sanitize(err.Error(), 300), "revision": current["revision"]}, 0666)
			lock.Close()
		}
		return fmt.Sprintf("CI worker dispatch was interrupted at %s; resume this session or run rkit session restore to reconcile %s", phase, dir)
	}
	opts := options{"--state": {"blocked"}, "--actor": {"hook"}, "--summary": {"CI worker launch failed: " + clip(err.Error(), 300)}, "--next-action": {"inspect the run and retry from a Herdr coordinator"}}
	if number(current["attempt"], 0) == 0 {
		opts["--increment-attempt"] = []string{""}
	}
	_, _ = run.Update(dir, opts)
	return "CI worker launch failed; durable details: " + filepath.Join(dir, "status.json")
}
func readEvent() object {
	b, _ := io.ReadAll(os.Stdin)
	v, _ := core.DecodeJSON(b)
	return obj(v)
}
func responseText(event object) string {
	var parts []string
	if s, ok := event["tool_response"].(string); ok {
		parts = append(parts, s)
	} else {
		for _, k := range []string{"stdout", "stderr", "output", "error"} {
			if s, ok := at(event, "tool_response", k).(string); ok {
				parts = append(parts, s)
			}
		}
	}
	if s, ok := event["error"].(string); ok {
		parts = append(parts, s)
	}
	return strings.Join(parts, "\n")
}
func boundWorker(dir, session string) bool {
	if dir == "" {
		return false
	}
	for attempt := 0; attempt < 3; attempt++ {
		s, err := status(dir)
		if err == nil {
			id := str(at(s, "worker", "assignment_id"))
			return id == "" || session != "" && at(s, "worker_session", "assignment_id") == id && at(s, "worker_session", "session_id") == session
		}
		if os.IsNotExist(err) {
			break
		}
		if attempt < 2 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	return false
}

type hook struct {
	cwd, session, command, output string
	lines                         []string
}

func (h *hook) add(message string) { h.lines = append(h.lines, message) }
func post() error {
	event := readEvent()
	if event["tool_name"] != "Bash" || boundWorker(os.Getenv("AI_HARNESS_RUN_DIR"), str(event["session_id"])) {
		return nil
	}
	cwd, _ := os.Getwd()
	h := hook{cwd: fallback(str(event["cwd"]), cwd), session: str(event["session_id"]), command: str(at(event, "tool_input", "command")), output: responseText(event)}
	err := h.route()
	if len(h.lines) > 0 {
		emit(object{"hookSpecificOutput": object{"hookEventName": "PostToolUse", "additionalContext": strings.Join(h.lines, "\n")}}, false)
	}
	return err
}
func (h *hook) route() error {
	matches := pullInOutput.FindAllStringSubmatch(h.output, -1)
	if len(matches) > 0 {
		command := self("worker start") + " <run-dir> --role ci-manager"
		if agents.CreatesPR(h.command) {
			for _, m := range matches[1:] {
				if m[0] != matches[0][0] {
					h.add("CI monitoring did not start: the output names more than one PR, so which one this command opened is unknown. Start it with \x60" + command + "\x60.")
					return nil
				}
			}
			if started, err := h.open(matches[0]); started || err != nil {
				return err
			}
		} else if strings.Contains(strings.Join(strings.Fields(h.command), " "), "gh pr create") {
			h.add("CI monitoring did not start: no command here starts with \x60gh pr create\x60 (wrapped in \x60bash -c\x60, a loop, or an \x60if\x60). Start it with \x60" + command + "\x60, or watch the checks yourself.")
		}
	}
	if agents.Foreground(h.command) == nil {
		if !updated.MatchString(h.output) {
			return nil
		}
		for _, marker := range []string{"[rejected]", "[remote rejected]", "failed to push", "fatal:"} {
			if strings.Contains(h.output, marker) {
				return nil
			}
		}
	}
	if push, ok := agents.ReadPush(h.command); ok && push != nil {
		h.push(*push)
	}
	return nil
}
func ledger(found []string) string {
	return filepath.Join(core.StateRoot(), "runs", run.RepoKey(found[1], found[2]), "github-pr-"+found[3])
}
func (h *hook) pane() (string, bool) {
	pane, err := origin.CoordinatorPane()
	if err != nil {
		h.add(err.Error())
		return "", false
	}
	return pane, true
}
func (h *hook) open(found []string) (bool, error) {
	url, num := found[0], found[3]
	n, err := strconv.ParseUint(num, 10, 64)
	if err != nil {
		return false, err
	}
	dir := ledger(found)
	root := fallback(git(h.cwd, "rev-parse", "--show-toplevel"), h.cwd)
	pane, _ := h.pane()
	routed := pane != "" && h.session != "" && origin.CallerSession() == h.session && (os.Getenv("HERDR_ENV") == "1" || origin.HasSessionBinding())
	trigger := object{"type": "github.pr.created", "native_watch": true, "session_origin": routed, "pr_url": url, "pr_number": n}
	created, err := run.Init(dir, options{
		"--run-id": {"github-pr-" + num}, "--kind": {"github-ci"}, "--cwd": {root},
		"--objective":        {"Monitor CI and review threads for " + url + " and return failure evidence or forward unread reviews when a decision is needed."},
		"--acceptance":       {"the PR watcher reports \x60settled\x60: checks settled and passed, the review bot finished or was not observed within the grace period, no unreplied thread", "a failed check is diagnosed with evidence and next action; review threads go to the coordinator"},
		"--coordinator-pane": {pane}, "--session-id": {h.session}, "--trigger-json": {compact(trigger)}, "--max-attempts": {"3"},
	})
	if err != nil {
		// MkdirAll reports ENOTDIR when the final path is a file. The
		// original hook reported mkdir's EEXIST for that same collision.
		var path *os.PathError
		if errors.As(err, &path) && path.Op == "mkdir" && errors.Is(err, syscall.ENOTDIR) {
			if info, statErr := os.Stat(path.Path); statErr == nil && !info.IsDir() {
				return false, errors.New("File exists (os error 17)")
			}
		}
		return false, err
	}
	if !created {
		h.add("CI run already exists; use durable state at " + dir)
		return false, nil
	}
	h.add(startWorker(dir, num, pane, "started", -1))
	return true, nil
}
