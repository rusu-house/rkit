package run

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"syscall"
)

const NoticeLimit = 10

// Notices are shared by the coordinator stop guard and dispatch-worker wait.
// A question stays open after the message has been seen.
type Notices struct {
	Active, Open, News  bool
	Messages, Questions []obj
	More                int
	Seen, Own           obj
}

func Inspect(s obj) Notices {
	worker, seen, stall := object(s["worker"]), object(s["coordinator_seen"]), object(s["stalled"])
	inbox := array(s["inbox_messages"])
	state := str(s["state"])
	unstarted := state == "queued" && str(worker["assignment_id"]) == ""
	active := !unstarted && (state == "running" || state == "queued" || state == "waiting")
	actor := str(s["actor"])
	mine := actor == "coordinator" || actor == "agent:coordinator" || strings.HasPrefix(actor, "coordinator:")
	moved := !active && !unstarted && !reflect.DeepEqual(seen["revision"], s["revision"])
	read, _ := messageCount(seen["messages"])
	from := int(min(uint64(len(inbox)), read))
	end := min(len(inbox), from+NoticeLimit)
	n := Notices{
		Active: active, Open: state == "blocked" || unstarted,
		News: moved && !mine || s["stalled"] != nil && !reflect.DeepEqual(seen["stalled"], stall["mark"]),
		More: len(inbox) - end,
		Seen: obj{"revision": s["revision"], "messages": end, "stalled": stall["mark"]},
	}
	if moved && mine {
		n.Own = obj{"revision": s["revision"], "messages": from}
	}
	for i, v := range inbox {
		m := object(v)
		if m["sender"] != "worker" {
			continue
		}
		if i >= from && i < end {
			n.News = true
			if m["kind"] != "report" {
				n.Messages = append(n.Messages, m)
			}
		}
		if !Terminal(state) && m["kind"] == "question" && !truth(m["answered_by"]) && SameAssignment(s, m) {
			n.Questions = append(n.Questions, m)
			n.Open = true
		}
	}
	return n
}

func ReadStatus(dir string) (obj, error) {
	guard, err := lock(dir)
	if err != nil {
		var code syscall.Errno
		if errors.As(err, &code) {
			reason := code.Error()
			return nil, fmt.Errorf("%s%s (os error %d)", strings.ToUpper(reason[:1]), reason[1:], code)
		}
		return nil, err
	}
	defer guard.Close()
	return status(dir)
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

func mergeSeen(known, seen obj) obj {
	merged := obj{"revision": nil, "messages": nil}
	var revision int64
	var messages uint64
	for _, values := range []obj{known, seen} {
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
func MarkSeen(dir string, seen obj) error {
	guard, err := lock(dir)
	if err != nil {
		return err
	}
	defer guard.Close()
	s, err := status(dir)
	if err != nil {
		return err
	}
	known := object(s["coordinator_seen"])
	merged := mergeSeen(known, seen)
	if reflect.DeepEqual(known, merged) {
		return nil
	}
	s["coordinator_seen"] = merged
	if object(s["stalled"])["kind"] == "unattended" && reflect.DeepEqual(merged["revision"], s["revision"]) {
		return saveSettled(dir, s, "coordinator")
	}
	return save(dir, s)
}
