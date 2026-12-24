package run

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"rkit/internal/agent"
	"rkit/internal/core"
	"rkit/internal/shell"
	"rkit/internal/worker"
	"slices"
	"strings"
	"unicode/utf8"
)

type workerHook struct {
	dir, role, worker, actor, session, pane, assignment string
	data                                                object
}

func readHook(name string) int {
	dir := os.Getenv("RKIT_RUN_DIR")
	var reader io.Reader = os.Stdin
	if name == "run-lifecycle" {
		if dir == "" || !core.IsFile(filepath.Join(dir, "status.json")) {
			return 0
		}
		reader = io.LimitReader(reader, 800000)
	}
	input, err := io.ReadAll(reader)
	if err != nil || name == "run-lifecycle" && utf8.RuneCount(input) > 200000 {
		return 0
	}
	if len(input) == 0 {
		input = []byte("{}")
	}
	value, err := core.DecodeJSON(input)
	data := core.Obj(value)
	if err != nil || data == nil {
		return 0
	}
	if name == "stop-run-guard" && dir == "" {
		// Native workers have a role but no run directory. Some hosts
		// invoke this guard directly, without an adapter event filter.
		if os.Getenv("RKIT_ROLE") != "" {
			return 0
		}
		if code := coordinatorStop(data); code != 0 {
			return code
		}
		return stopChecks(data)
	}
	role := env("RKIT_ROLE", "worker")
	worker := env("RKIT_WORKER_ID", role)
	if worker == "" && name == "stop-run-guard" {
		worker = role
	}
	h := workerHook{dir: dir, role: role, worker: worker, actor: "worker:" + worker, session: core.Str(data["session_id"]), pane: os.Getenv("HERDR_PANE_ID"), assignment: os.Getenv("RKIT_ASSIGNMENT_ID"), data: data}
	s, err := Status(dir)
	if err != nil || !h.matches(s) {
		return 0
	}
	if name == "stop-run-guard" {
		return h.stop()
	}
	return h.lifecycle(s)
}

func (h workerHook) matches(s object) bool {
	w := core.Obj(s["worker"])
	return (!core.Truth(w["name"]) || w["name"] == h.worker) && (!core.Truth(w["pane_id"]) || h.pane == "" || w["pane_id"] == h.pane) && (!core.Truth(w["assignment_id"]) || h.assignment == "" || w["assignment_id"] == h.assignment)
}
func (h workerHook) bound(s object) bool {
	return bound(s, h.session) && (!core.Truth(s["followup_request"]) || core.Obj(s["followup_request"])["receipt_session"] == h.session)
}
func (h workerHook) checked(s object) error {
	if !h.matches(s) || !h.bound(s) {
		return errors.New("session is not bound to the current assignment")
	}
	return assertWorker(s)
}
func (h workerHook) withStatus(fn func(object) error) error {
	guard, err := lock(h.dir)
	if err != nil {
		return err
	}
	defer guard.Close()
	s, err := Status(h.dir)
	if err != nil {
		return err
	}
	if err := h.checked(s); err != nil {
		return err
	}
	return fn(s)
}
func (h workerHook) checkpoint(state, summary, next string, d display) error {
	o := options{"--state": {state}, "--actor": {h.actor}, "--summary": {summary}, "--next-action": {next}}
	if state == "waiting" || state == "running" {
		o["--lease-seconds"] = []string{"86400"}
	}
	err := h.withStatus(func(s object) error {
		r, err := Spec(h.dir)
		if err != nil {
			return err
		}
		if err := transition(h.dir, r, s, o, nil, nil); err != nil {
			return err
		}
		return progress(h.dir, s, d)
	})
	if err != nil {
		return err
	}
	return ReconcileParent(h.dir)
}
func (h workerHook) pulse() error {
	return h.withStatus(func(s object) error {
		r, err := Spec(h.dir)
		if err != nil {
			return err
		}
		if mode(r) != "execution" {
			return errors.New("coordination sessions do not own worker heartbeats")
		}
		return heartbeat(h.dir, s, h.actor, 86400)
	})
}
func (h workerHook) claim() {
	s, err := Status(h.dir)
	if err != nil || Terminal(s["state"]) {
		return
	}
	d := display{done: []string{"Worker process started and claimed the lease."}, evidence: []string{"session_id=" + h.session}, blockers: []string{}}
	if h.checkpoint("running", h.role+" session started", "read run.json and execute the assigned objective", d) == nil {
		fmt.Println(renderGuide(h.dir, h.role))
	}
}
func (h workerHook) notice(kind, key, body string) error {
	var added bool
	err := h.withStatus(func(s object) error {
		if key == "" {
			key = fmt.Sprintf("hook:%s:%d", kind, rev(s))
		}
		if body == "" {
			body = "Read " + h.dir + "/status.json and progress.md."
		}
		var err error
		_, added, err = Store(s, "worker", kind, key, body, "")
		if err != nil || !added {
			return err
		}
		return save(h.dir, s)
	})
	if err == nil && added {
		NotifyInbox()
	}
	return err
}
func (h workerHook) lifecycle(s object) int {
	w := core.Obj(s["worker"])
	hook := core.Str(h.data["hook_event_name"])
	if h.channelOpen(w, hook) && worker.Observe(h.dir, h.assignment, h.session, hook == "SessionEnd") != nil {
		return 0
	}
	inboxCLI := shell.Quote(core.Executable()) + " inbox " + shell.Quote(core.RealPath(h.dir))
	switch hook {
	case "SessionEnd":
		return 0
	case "PreToolUse":
		if h.handleCommand() {
			return 2
		}
	case "UserPromptSubmit":
		if h.bindSession(false) {
			h.claim()
		}
		request := core.Obj(s["followup_request"])
		if core.Truth(w["assignment_id"]) && bound(s, h.session) && request["delivery"] == "inbox" && request["outcome"] == "pending" {
			fmt.Printf("A follow-up awaits receipt. Run %s pull, then acknowledge its receipt.\n", inboxCLI)
		}
		return 0
	case "SessionStart":
		if !h.bound(s) && h.bindSession(true) {
			s, _ = Status(h.dir)
		}
	}
	if !h.bound(s) {
		return 0
	}
	switch hook {
	case "SessionStart":
		h.claim()
	case "PreToolUse":
		if h.data["tool_name"] == "AskUserQuestion" {
			return h.question(inboxCLI)
		}
		if h.data["tool_name"] == "Bash" {
			_ = h.pulse()
		}
	case "PostToolUse", "PostToolUseFailure":
		_ = h.pulse()
	case "PreCompact", "PostCompact":
		if h.pulse() == nil {
			h.compacted(hook == "PreCompact")
		}
	}
	return 0
}

func (h workerHook) channelOpen(w object, hook string) bool {
	key := agent.Lookup(core.Str(w["kind"])).ChannelKey
	return key != "" && core.Truth(core.Obj(w["routing"])[key]) && slices.Contains([]string{"SessionStart", "SessionEnd", "UserPromptSubmit"}, hook) &&
		h.session != "" && w["assignment_id"] == h.assignment && w["pane_id"] == h.pane
}

func (h workerHook) compacted(before bool) {
	if before {
		_ = h.withStatus(func(s object) error {
			if Terminal(s["state"]) {
				return nil
			}
			return event(h.dir, "context.compacting", h.actor, object{"state": s["state"], "revision": rev(s)})
		})
		return
	}
	_ = core.PrintJSON(object{"systemMessage": "Context was compacted. Re-read " + h.dir + "/run.json, status.json, progress.md, and the tail of events.jsonl before continuing."}, false)
}

func (h workerHook) question(inboxCLI string) int {
	question := h.data["tool_input"]
	if !core.Truth(question) {
		question = object{}
	}
	body := spaced(question)
	d := display{done: []string{}, evidence: []string{"AskUserQuestion was invoked."}, blockers: []string{body}, decision: body}
	if h.checkpoint("blocked", "worker requested external input", "coordinator classifies and answers or escalates the decision", d) != nil {
		return 0
	}
	key := ""
	if id := core.Str(h.data["tool_use_id"]); id != "" {
		key = "hook:question:" + core.Digest(h.session+"\x00"+id)
	}
	if err := h.notice("question", key, body); err != nil {
		fmt.Fprintln(os.Stderr, "Question could not be saved in the inbox:", clean(err.Error()))
	} else {
		fmt.Fprintf(os.Stderr, "Question saved in the coordinator inbox. Check for a reply with %s list.\n", inboxCLI)
	}
	return 2
}

func (h workerHook) foreground() []string {
	input := core.Obj(h.data["tool_input"])
	if h.data["tool_name"] != "Bash" || core.Truth(input["run_in_background"]) {
		return nil
	}
	return shell.Foreground(core.Str(input["command"]))
}
func trusted(name string) bool {
	return name == core.Executable() || name == core.RealPath(core.Executable())
}
func (h workerHook) handleCommand() bool {
	argv := h.foreground()
	if len(argv) == 0 {
		return false
	}
	if len(argv) < 4 || !trusted(argv[0]) || argv[1] != "inbox" || argv[2] != core.RealPath(h.dir) {
		return false
	}
	if _, ok := Inbox.Child(argv[3]); !ok {
		return false
	}
	o, err := parseInbox(argv[3], argv[4:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "Harness inbox command has invalid options.")
		return true
	}
	v, err := executeInbox(core.RealPath(h.dir), argv[3], caller{side: "worker", session: h.session}, o)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Harness inbox error:", clean(err.Error()))
	} else {
		data, _ := core.EncodeJSON(v, false)
		fmt.Fprintf(os.Stderr, "Harness inbox handled this command: %s", data)
	}
	return true
}

func pastedPrompt(prompt string) string {
	text := strings.TrimSpace(prompt)
	rest, ok := strings.CutPrefix(text, "<pasted_content")
	if !ok || !(strings.HasPrefix(rest, " ") || strings.HasPrefix(rest, ">")) {
		return text
	}
	attr, body, ok := strings.Cut(rest, ">")
	if ok {
		if inner, _, ok := strings.Cut(body, "</pasted_content"+attr+">"); ok {
			return strings.TrimSpace(inner)
		}
	}
	return text
}

// A pane can outlive the conversation that inherited its environment. Bind
// only the session that received this assignment, or a verified resume.
func (h workerHook) bindSession(resume bool) bool {
	prompt := pastedPrompt(core.Str(h.data["prompt"]))
	source := core.Str(h.data["source"])
	if h.session == "" {
		return false
	}
	if resume {
		if h.pane == "" || !slices.Contains([]string{"resume", "compact", "clear"}, source) {
			return false
		}
	} else if !strings.HasPrefix(prompt, "[HERDR-WORKER]") {
		return false
	}
	guard, err := lock(h.dir)
	if err != nil {
		return false
	}
	defer guard.Close()
	s, err := Status(h.dir)
	if err != nil || Terminal(s["state"]) || !h.matches(s) || assertWorker(s) != nil {
		return false
	}
	w, b, request := core.Obj(s["worker"]), core.Obj(s["worker_session"]), core.Obj(s["followup_request"])
	assignment := core.Str(w["assignment_id"])
	if assignment == "" {
		return false
	}
	binding := object{"assignment_id": assignment, "session_id": h.session, "bound_at": core.Timestamp()}
	fields := object{"assignment_id": assignment, "session_id": h.session}
	kind := "worker.session_bound"
	if resume {
		previous := b["session_id"]
		if w["pane_id"] != h.pane || b["assignment_id"] != assignment || !core.Truth(previous) || previous == h.session {
			return false
		}
		if core.Truth(request) {
			if request["outcome"] != "received" || request["receipt_session"] != core.Str(previous) {
				return false
			}
			request["session_id"], request["receipt_session"], request["previous_session_id"] = h.session, h.session, previous
		}
		kind = "worker.session_rebound"
		binding["previous_session_id"], binding["source"] = previous, source
		fields["previous_session_id"], fields["source"] = previous, source
	} else {
		if !strings.Contains(prompt, assignment) {
			return false
		}
		if core.Truth(request) {
			if request["delivery"] == "inbox" || !strings.Contains(prompt, "Request "+core.Str(request["token"])+".") || request["session_id"] != h.session || !bound(s, h.session) || core.Truth(request["receipt_session"]) {
				return false
			}
			request["receipt_session"], request["received_at"], request["outcome"] = h.session, core.Timestamp(), "received"
		} else if bound(s, h.session) {
			return false
		}
	}
	s["worker_session"] = binding
	touch(s)
	fields["revision"] = rev(s)
	return save(h.dir, s) == nil && event(h.dir, kind, h.actor, fields) == nil
}
