package run

import (
	"encoding/json"
	"reflect"
	"rkit/internal/core"
	"strconv"
	"strings"
)

const NoticeLimit = 10

// Notices are shared by the coordinator stop guard and worker wait.
// A question stays open after the message has been seen.
type Notices struct {
	Active, Open, News  bool
	Messages, Questions []object
	More                int
	Seen, Own           object
}

// UpdatedByCoordinator identifies the coordinator's own updates. They do not
// require an unread notification or a reminder about an unattended session.
func UpdatedByCoordinator(s object) bool {
	actor := core.Str(s["actor"])
	return actor == "coordinator" || actor == "agent:coordinator" || strings.HasPrefix(actor, "coordinator:")
}

func Inspect(s object) Notices {
	worker, seen, stall := core.Obj(s["worker"]), core.Obj(s["coordinator_seen"]), core.Obj(s["stalled"])
	inbox := core.Array(s["inbox_messages"])
	state := core.Str(s["state"])
	unstarted := state == "queued" && core.Str(worker["assignment_id"]) == ""
	active := !unstarted && (state == "running" || state == "queued" || state == "waiting")
	mine := UpdatedByCoordinator(s)
	moved := !active && !unstarted && !reflect.DeepEqual(seen["revision"], s["revision"])
	read, _ := messageCount(seen["messages"])
	from := int(min(uint64(len(inbox)), read))
	end := min(len(inbox), from+NoticeLimit)
	n := Notices{
		Active: active, Open: state == "blocked" || unstarted,
		News: moved && !mine || s["stalled"] != nil && !reflect.DeepEqual(seen["stalled"], stall["mark"]),
		More: len(inbox) - end,
		Seen: object{"revision": s["revision"], "messages": end, "stalled": stall["mark"]},
	}
	if moved && mine {
		n.Own = object{"revision": s["revision"], "messages": from}
	}
	for i, v := range inbox {
		m := core.Obj(v)
		if m["sender"] != "worker" {
			continue
		}
		if i >= from && i < end {
			n.News = true
			if m["kind"] != "report" {
				n.Messages = append(n.Messages, m)
			}
		}
		if !Terminal(state) && m["kind"] == "question" && !core.Truth(m["answered_by"]) && SameAssignment(s, m) {
			n.Questions = append(n.Questions, m)
			n.Open = true
		}
	}
	return n
}

// ReadStatus returns a snapshot without keeping the state lock.
func ReadStatus(dir string) (object, error) {
	s, guard, err := LockStatus(dir)
	if err != nil {
		return nil, err
	}
	guard.Close()
	return s, nil
}

// Ignore malformed counters. In particular a string in a damaged record
// must never be used to skip a batch of unread messages.
func counter(v any) json.Number {
	switch n := v.(type) {
	case json.Number:
		return n
	case int:
		return json.Number(strconv.Itoa(n))
	case int64:
		return json.Number(strconv.FormatInt(n, 10))
	}
	return ""
}

func messageCount(v any) (uint64, error) {
	return strconv.ParseUint(counter(v).String(), 10, 64)
}

func mergeSeen(known, seen object) object {
	merged := object{"revision": nil, "messages": nil}
	var revision int64
	var messages uint64
	for _, values := range []object{known, seen} {
		if n, err := counter(values["revision"]).Int64(); err == nil && (merged["revision"] == nil || n > revision) {
			revision, merged["revision"] = n, counter(values["revision"])
		}
		if n, err := messageCount(values["messages"]); err == nil && (merged["messages"] == nil || n > messages) {
			messages, merged["messages"] = n, counter(values["messages"])
		}
		if values["stalled"] != nil {
			merged["stalled"] = values["stalled"]
		}
	}
	return merged
}

// MarkSeen re-reads under lock. Two concurrent waits can finish in either
// order, and neither may move a revision or inbox position backwards.
func MarkSeen(dir string, seen object) error {
	s, guard, err := LockStatus(dir)
	if err != nil {
		return err
	}
	defer guard.Close()
	known := core.Obj(s["coordinator_seen"])
	merged := mergeSeen(known, seen)
	if reflect.DeepEqual(known, merged) {
		return nil
	}
	s["coordinator_seen"] = merged
	if core.Obj(s["stalled"])["kind"] == "unattended" && reflect.DeepEqual(merged["revision"], s["revision"]) {
		return saveSettled(dir, s, "coordinator")
	}
	return save(dir, s)
}
