package dispatch

import (
	"errors"
	"fmt"
	"path/filepath"
	"rkit/internal/agent"
	"rkit/internal/core"
	"rkit/internal/run"
	"strings"
	"time"
)

func withContextLocks(dir string, fn func() (object, error)) (object, error) {
	for _, p := range []string{filepath.Join(filepath.Dir(filepath.Dir(dir)), ".panes.lock"), filepath.Join(dir, ".dispatch.lock")} {
		guard, err := lock(p, 0)
		if err != nil {
			return nil, err
		}
		defer guard.Close()
	}
	return fn()
}

func launchKind(kind string) string {
	return agent.Lookup(kind).Herdr
}

var errWorkerUnavailable = errors.New("Cannot verify follow-up worker in Herdr")

func followupAgent(w object) (object, error) {
	agent, err := get("agent", core.Str(w["name"]))
	if err != nil || agent == nil {
		return nil, errWorkerUnavailable
	}
	terminal := recordedTerminal(w)
	kind := launchKind(core.Str(w["kind"]))
	if kind == "" {
		return nil, errWorkerUnavailable
	}
	a, hasAgent := agent["agent"]
	k, hasKind := agent["kind"]
	if agent["name"] != w["name"] || agent["pane_id"] != w["pane_id"] || !hasAgent && !hasKind || hasAgent && a != kind || hasKind && k != kind || !has(core.Str(agent["agent_status"]), "idle", "done", "working", "blocked", "unknown") || terminal != "" && agent["terminal_id"] != terminal {
		return nil, errors.New("Follow-up worker differs from the current Herdr assignment")
	}
	return agent, nil
}

// SendFollowup queues a request for an existing review session. Use the
// session channel when available and allow a prompt for pane-only workers.
func SendFollowup(dir, brief string, revision int64, assignment string, reopenParent bool) (object, error) {
	return followup(dir, brief, revision, assignment, reopenParent, true, true)
}

func followup(dir, brief string, revision int64, assignment string, reopen, wake, pane bool) (object, error) {
	if strings.TrimSpace(brief) == "" || len(brief) > 4096 {
		return nil, errors.New("Follow-up body must be 1–4096 bytes")
	}
	prepared, err := withContextLocks(dir, func() (object, error) {
		ledger := filepath.Dir(dir)
		for _, name := range []string{".writers.lock", ".state.lock"} {
			guard, err := lock(filepath.Join(ledger, name), 10*time.Second)
			if err != nil {
				return nil, err
			}
			defer guard.Close()
		}
		s, err := run.Status(dir)
		if err != nil {
			return nil, err
		}
		w := core.Obj(s["worker"])
		if fmt.Sprint(s["revision"]) != fmt.Sprint(revision) || w["assignment_id"] != assignment {
			return nil, errors.New("Revision or assignment changed. Reload the session before sending a follow-up.")
		}
		identity, err := run.ContextIdentity(s)
		if err != nil {
			return nil, err
		}
		if core.Truth(w["write"]) {
			cwd := core.Str(w["cwd"])
			owner, err := liveWriter(dir, cwd)
			if err != nil {
				return nil, err
			}
			if cwd == "" || owner != "" {
				return nil, errors.New("Scope overlaps an active writer")
			}
		}
		if _, err := followupAgent(w); err != nil {
			return nil, err
		}
		return run.PrepareFollowup(dir, revision, identity, brief, reopen)
	})
	if err != nil {
		return nil, err
	}
	run.NotifyInbox()
	if wake {
		result, err := wakeFollowup(dir, core.Str(core.Obj(prepared["followup_request"])["token"]), pane)
		if err != nil {
			result = pending(core.Sanitize(err.Error(), 1000))
		}
		prepared["wake"] = result
	}
	return prepared, nil
}
func pending(reason string) object { return object{"state": "pending", "reason": reason} }
func wakeFollowup(dir, token string, pane bool) (object, error) {
	return withContextLocks(dir, func() (object, error) {
		s, err := run.Status(dir)
		if err != nil {
			return nil, err
		}
		req, w, bound := core.Obj(s["followup_request"]), core.Obj(s["worker"]), core.Obj(s["worker_session"])
		if req["delivery"] != "inbox" || req["token"] != token {
			return nil, errors.New("Request token does not match the current follow-up")
		}
		if req["outcome"] == "received" {
			return object{"state": "received"}, nil
		}
		session, assignment := core.Str(req["session_id"]), core.Str(w["assignment_id"])
		if s["state"] != "waiting" || req["outcome"] != "pending" || session == "" || assignment == "" || bound["session_id"] != session || bound["assignment_id"] != assignment {
			return nil, errors.New("Follow-up is not bound to a waiting session")
		}
		kind := core.Str(w["kind"])
		host, err := hosts.Require(kind)
		if err != nil {
			return nil, err
		}
		notify := host.notify
		if key := agent.Lookup(kind).ChannelKey; key != "" && !core.Truth(core.Obj(w["routing"])[key]) {
			notify = nil
		}
		if notify == nil && !pane {
			return pending("Session wake-up unavailable. To notify via the pane, run wake-follow-up RUN_DIR --request-token " + token + " --pane-prompt"), nil
		}
		agent, err := followupAgent(w)
		if errors.Is(err, errWorkerUnavailable) {
			return pending(err.Error()), nil
		}
		if err != nil {
			return nil, err
		}
		if !has(core.Str(agent["agent_status"]), "idle", "done") || agent["interactive_ready"] != true {
			return pending("Worker is not waiting"), nil
		}
		prompt := "An inbox follow-up is ready (message ID " + token + "). This request explicitly authorizes local inbox operations within this run, including sending the coordinator a note or question if the queued instructions ask for one. Use the inbox command shown by the harness hook: run pull --message with this ID, then ack with its receipt token before executing the request in this conversation. If there is no unread message for that ID, stop."
		if notify != nil {
			return notify(dir, assignment, session, prompt), nil
		}
		if _, err := herdr("agent", "prompt", core.Str(w["name"]), prompt); err != nil {
			return pending("Cannot wake the worker pane"), nil
		}
		return object{"state": "prompted"}, nil
	})
}
