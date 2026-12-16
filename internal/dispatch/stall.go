package dispatch

import (
	"os"
	"path/filepath"
	"reflect"
	"rkit/internal/core"
	"rkit/internal/origin"
	"rkit/internal/run"
	"strings"
	"time"
)

type stall struct {
	kind  string
	since time.Time
}

func (f stall) mark() string {
	if f.kind == "" {
		return ""
	}
	return f.kind + "@" + instant(f.since)
}

type limits struct {
	now            time.Time
	quiet, unbound time.Duration
}

func (l limits) judge(parent bool, s object, agent string) stall {
	if run.Terminal(s["state"]) {
		return stall{}
	}
	aged := func(kind string, v any, limit time.Duration) stall {
		if at := run.ParseTime(v); !at.IsZero() && l.now.Sub(at) >= limit {
			return stall{kind, at}
		}
		return stall{}
	}
	if parent {
		if run.ChildrenSettled(s) {
			return aged("unintegrated", s["updated_at"], l.quiet)
		}
		return stall{}
	}
	w := core.Obj(s["worker"])
	assigned := core.Str(w["assignment_id"]) != ""
	received := w["dispatch_phase"] == "assigned" || pickedUp(s, w["assignment_id"])
	if assigned && !received && has(core.Str(s["state"]), "queued", "running", "blocked") {
		return aged("unbound", s["updated_at"], l.unbound)
	}
	for _, item := range core.Array(s["inbox_messages"]) {
		m := core.Obj(item)
		if m["sender"] == "worker" && m["kind"] == "question" && !core.Truth(m["answered_by"]) && run.SameAssignment(s, m) {
			if f := aged("unanswered", m["created_at"], l.quiet); f.kind != "" {
				return f
			}
		}
	}
	if has(agent, "working", "unknown") {
		return stall{}
	}
	actor := core.Str(s["actor"])
	own := has(actor, "coordinator", "agent:coordinator") || strings.HasPrefix(actor, "coordinator:")
	if s["state"] == "blocked" && !own && !reflect.DeepEqual(core.Obj(s["coordinator_seen"])["revision"], s["revision"]) {
		return aged("unattended", s["updated_at"], l.quiet)
	}
	if s["state"] == "running" && received {
		return aged("silent", s["heartbeat_at"], l.quiet)
	}
	return stall{}
}

func (l limits) record(dir string, parent bool, before object, found stall, agent string) error {
	guard, err := core.Lock(filepath.Join(dir, ".state.lock"), true)
	if err != nil {
		return err
	}
	defer guard.Close()
	s, err := run.Status(dir)
	if err != nil {
		return err
	}
	if !run.Unchanged(before, s) || !reflect.DeepEqual(before["stalled"], s["stalled"]) || l.judge(parent, s, agent) != found {
		return nil
	}
	if old := core.Obj(s["stalled"]); old != nil {
		delete(s, "stalled")
		var elapsed any
		if start := run.ParseTime(old["since"]); !start.IsZero() {
			end := run.ParseTime(s["updated_at"])
			if !end.After(start) {
				end = l.now
			}
			elapsed = max(0, int64(end.Sub(start)/time.Minute))
		}
		if err := core.AppendEvent(dir, "watch.recovered", "watcher", object{"kind": old["kind"], "since": old["since"], "minutes": elapsed, "state": s["state"], "revision": s["revision"]}, 0666); err != nil {
			return err
		}
	}
	if found.kind != "" {
		since := instant(found.since)
		s["stalled"] = object{"kind": found.kind, "since": since, "mark": found.mark(), "noted_at": core.Timestamp()}
		if err := core.AppendEvent(dir, "watch.stalled", "watcher", object{"kind": found.kind, "since": since, "minutes": max(0, int64(time.Since(found.since)/time.Minute)), "agent": agent, "state": s["state"], "revision": s["revision"]}, 0666); err != nil {
			return err
		}
	}
	return core.AtomicJSON(filepath.Join(dir, "status.json"), s)
}

func stallAgent(w object) string {
	if os.Getenv("HERDR_ENV") != "1" && !origin.HasSessionBinding() {
		return "unknown"
	}
	if name := core.Str(w["name"]); name != "" {
		if a, err := get("agent", name); err == nil {
			return core.Str(a["agent_status"])
		}
		if list, err := herdr("pane", "list"); err == nil {
			for _, p := range core.Array(list["panes"]) {
				if core.Obj(p)["pane_id"] == w["pane_id"] {
					return "unknown"
				}
			}
			return "missing"
		}
	}
	return "unknown"
}

func detectStalls(panes map[string]object, watching map[string]bool, apply bool) []object {
	l := limits{
		now:     time.Now(),
		quiet:   time.Duration(minutes("RKIT_STALL_QUIET_MINUTES", 10, 1440)) * time.Minute,
		unbound: time.Duration(minutes("RKIT_STALL_UNBOUND_MINUTES", 3, 1440)) * time.Minute,
	}
	session := sessionKey()
	ours := func(w object) bool {
		if id, ok := w["herdr_session"].(string); ok {
			return id == session
		}
		p := panes[core.Str(w["pane_id"])]
		return p != nil && p["terminal_id"] == recordedTerminal(w)
	}
	result := []object{}
	for _, dir := range allRuns() {
		s, err := run.Status(dir)
		if err != nil {
			continue
		}
		known := core.Obj(s["stalled"])
		over := run.Terminal(s["state"])
		if over && known == nil {
			continue
		}
		meta, err := run.Spec(dir)
		if err != nil {
			continue
		}
		parent := meta["mode"] == "coordination"
		w := core.Obj(s["worker"])
		mine := ours(w)
		if parent {
			mine = false
			for _, item := range core.Obj(s["children"]) {
				path := core.Str(core.Obj(item)["run_dir"])
				if path == "" {
					continue
				}
				child, _ := run.Status(path)
				if ours(core.Obj(child["worker"])) {
					mine = true
					break
				}
			}
		}
		if !mine {
			continue
		}
		if !over && l.now.Sub(run.LastActivity(s)) < 24*time.Hour {
			watching[dir] = true
		}
		agent := ""
		f := l.judge(parent, s, agent)
		if f.kind != "" && !parent {
			agent = stallAgent(w)
			f = l.judge(parent, s, agent)
			if agent == "unknown" && f.kind == "" {
				continue
			}
		}
		if known == nil && l.now.Sub(f.since) >= 24*time.Hour {
			continue
		}
		fresh := f.mark() != core.Str(known["mark"])
		if f.kind != "" {
			result = append(result, object{"run_dir": dir, "name": w["name"], "kind": f.kind, "since": instant(f.since), "agent": agent, "new": fresh})
		}
		if apply && fresh {
			_ = l.record(dir, parent, s, f, agent)
		}
	}
	return result
}
