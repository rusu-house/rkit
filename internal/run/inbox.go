package run

import (
	"ai-harness/internal/core"
	"ai-harness/internal/origin"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

type caller struct{ side, session, pane, owner, recipient string }

func inbox(args []string) (any, error) {
	pos := 0
	seenDir := false
	for pos < len(args) {
		a := args[pos]
		if a == "--side" || a == "--session-id" {
			pos += 2
			continue
		}
		if strings.HasPrefix(a, "--side=") || strings.HasPrefix(a, "--session-id=") {
			pos++
			continue
		}
		if seenDir {
			break
		}
		seenDir = true
		pos++
	}
	if pos >= len(args) {
		return nil, errors.New("Missing inbox action")
	}
	path, root, err := parse(args[:pos], Inbox, true)
	if err != nil {
		return nil, err
	}
	assigned := os.Getenv("AI_HARNESS_RUN_DIR") != ""
	defaultSide := "coordinator"
	if assigned {
		defaultSide = "worker"
	}
	c := caller{side: root.get("--side", defaultSide), session: root.text("--session-id")}
	if c.side != "worker" && c.side != "coordinator" {
		return nil, fmt.Errorf("--side must be coordinator or worker, got %s", c.side)
	}
	cmd := args[pos]
	o, err := parseInbox(cmd, args[pos+1:])
	if err != nil {
		return nil, err
	}
	if c.side == "coordinator" && !assigned {
		c.pane, err = origin.SessionPane()
		if err != nil {
			return nil, err
		}
		c.owner = core.CallerSession()
	}
	return executeInbox(Resolve(path), cmd, c, o)
}

func parseInbox(cmd string, args []string) (options, error) {
	spec, ok := Inbox.Child(cmd)
	if !ok {
		return nil, fmt.Errorf("Unknown subcommand: %s", cmd)
	}
	_, o, err := parse(args, spec, false)
	if err != nil {
		return nil, err
	}
	if limit := o.number("--limit", 20); cmd == "pull" && (limit < 1 || limit > 100) {
		return nil, fmt.Errorf("--limit must be an integer from 1 to 100, got %s", o.text("--limit"))
	}
	if cmd == "send" && !slices.Contains([]string{"question", "request", "note"}, o.text("--kind")) {
		return nil, fmt.Errorf("--kind must be question, request, or note, got %s", o.text("--kind"))
	}
	return o, nil
}

func assertWorker(s obj) error {
	w := object(s["worker"])
	if !truth(w) {
		return nil
	}
	for _, pair := range [][2]string{{"name", "AI_HARNESS_WORKER_ID"}, {"pane_id", "HERDR_PANE_ID"}, {"assignment_id", "AI_HARNESS_ASSIGNMENT_ID"}} {
		key, value := pair[0], os.Getenv(pair[1])
		if truth(w[key]) && value != "" && w[key] != value {
			return fmt.Errorf("stale worker %s: expected %s, observed %s", key, str(w[key]), value)
		}
	}
	if raw := os.Getenv("AI_HARNESS_ATTEMPT"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return errors.New("invalid worker attempt")
		}
		if attempt(s) != n {
			return fmt.Errorf("stale worker attempt: expected %v, observed %d", s["attempt"], n)
		}
	}
	return nil
}
func bound(s obj, session string) bool {
	id, workerSession := object(s["worker"])["assignment_id"], object(s["worker_session"])
	return !truth(id) || (session != "" && reflect.DeepEqual(workerSession["assignment_id"], id) && workerSession["session_id"] == session)
}
func (c caller) authorize(dir string, r, s obj) (string, error) {
	assigned := os.Getenv("AI_HARNESS_RUN_DIR")
	w := object(s["worker"])
	if c.side == "worker" {
		if assigned != "" && Resolve(assigned) != dir {
			return "", errors.New("this worker is assigned to a different session")
		}
		if err := assertWorker(s); err != nil {
			return "", err
		}
		if !truth(w["assignment_id"]) || !bound(s, c.session) {
			return "", errors.New("session is not bound to the current assignment")
		}
		return c.session, nil
	}
	if assigned != "" {
		return "", errors.New("a worker cannot access the coordinator inbox")
	}
	parent, err := ParentDir(dir, r)
	if err != nil {
		return "", err
	}
	if parent != "" {
		r, err = readRun(parent)
		if err != nil {
			return "", err
		}
	}
	coord := object(r["coordinator"])
	if object(r["trigger"])["session_origin"] == true {
		if c.owner != "" && c.pane != "" && coord["session_id"] == c.owner {
			return c.owner, nil
		}
		return "", errors.New("Coordinator conversation does not match this work session")
	}
	pane := str(coord["pane_id"])
	if truth(w["coordinator_pane"]) {
		pane = str(w["coordinator_pane"])
	}
	if pane == "" {
		return "local-coordinator", nil
	}
	// The current dispatcher may differ from the session creator. Only
	// a verified conversation can follow the assignment across panes.
	owner := str(w["coordinator_session"])
	if owner == "" {
		owner = str(coord["session_id"])
	}
	if c.pane != "" && owner != "" {
		if c.owner != owner {
			return "", errors.New("Coordinator conversation does not match this work session")
		}
		return owner, nil
	}
	if c.pane == "" {
		c.pane = os.Getenv("HERDR_PANE_ID")
	}
	if c.pane != pane {
		return "", errors.New("coordinator pane does not match this session")
	}
	return pane, nil
}

func received(s obj, side string) []obj {
	var items []obj
	for _, v := range array(s["inbox_messages"]) {
		m := object(v)
		if m != nil && m["sender"] != side && (side == "coordinator" || SameAssignment(s, m)) {
			items = append(items, m)
		}
	}
	request := object(s["followup_request"])
	if side == "worker" && request["delivery"] == "inbox" && (s["state"] == "waiting" || request["outcome"] == "received") {
		items = append(items, request)
	}
	return items
}
func view(m obj) obj {
	if m["delivery"] == "inbox" {
		return obj{"id": m["token"], "sender": "coordinator", "kind": "followup", "body": m["brief"], "created_at": m["requested_at"], "acked": m["outcome"] == "received", "archive": m["archive"]}
	}
	result := maps.Clone(m)
	delete(result, "receipt")
	return result
}
func list(dir string, c caller) ([]obj, error) {
	r, err := readRun(dir)
	if err != nil {
		return nil, err
	}
	s, err := status(dir)
	if err != nil {
		return nil, err
	}
	items := []obj{}
	if mode(r) == "execution" {
		if _, err := c.authorize(dir, r, s); err != nil {
			return nil, err
		}
		for _, m := range received(s, c.side) {
			item := view(m)
			item["run_dir"] = dir
			items = append(items, item)
		}
		return items, nil
	}
	if c.side != "coordinator" {
		return nil, errors.New("a worker inbox must belong to an execution session")
	}
	if _, err := c.authorize(dir, r, nil); err != nil {
		return nil, err
	}
	children := object(s["children"])
	for _, id := range sorted(children) {
		path := str(object(children[id])["run_dir"])
		child, err := readRun(path)
		if err != nil {
			return nil, err
		}
		parent, err := ParentDir(path, child)
		if err != nil {
			return nil, err
		}
		if parent != dir {
			return nil, errors.New("inbox child does not belong to its coordinator")
		}
		entries, err := list(path, c)
		if err != nil {
			return nil, err
		}
		items = append(items, entries...)
	}
	sort.SliceStable(items, func(i, j int) bool { return str(items[i]["created_at"]) < str(items[j]["created_at"]) })
	return items, nil
}

func executeInbox(dir, cmd string, c caller, o options) (any, error) {
	if cmd == "list" {
		return list(dir, c)
	}
	r, err := readRun(dir)
	if err != nil {
		return nil, err
	}
	if mode(r) != "execution" {
		return nil, errors.New("select the execution session shown in inbox list")
	}
	var parent string
	if cmd == "ack" && c.side == "worker" {
		parent, err = ParentDir(dir, r)
		if err != nil {
			return nil, err
		}
	}
	result, added, followup, err := inboxLocked(dir, parent, cmd, c, o)
	if err != nil {
		return nil, err
	}
	if followup {
		if err := ReconcileParent(dir); err != nil {
			return nil, err
		}
	}
	if added {
		NotifyInbox()
	}
	return result, nil
}
func NotifyInbox() {
	if os.Getenv("HERDR_ENV") != "1" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "herdr", "notification", "show", "Rusu Kit に新しいメッセージが届きました")
	_ = command.Run()
}
func inboxLocked(dir, parent, cmd string, c caller, o options) (result any, added, followup bool, err error) {
	if parent != "" {
		p, e := lock(parent)
		if e != nil {
			return nil, false, false, e
		}
		defer p.Close()
	}
	guard, err := lock(dir)
	if err != nil {
		return
	}
	defer guard.Close()
	s, err := status(dir)
	if err != nil {
		return
	}
	r, err := readRun(dir)
	if err != nil {
		return
	}
	c.recipient, err = c.authorize(dir, r, s)
	if err != nil {
		return
	}
	before := rev(s)
	switch cmd {
	case "send", "reply":
		if !truth(object(s["worker"])["assignment_id"]) {
			err = errors.New("messages require a current worker assignment")
			return
		}
		if strings.HasPrefix(o.text("--key"), "hook:") {
			err = errors.New("hook message keys are reserved")
			return
		}
		result, added, err = Store(s, c.side, o.get("--kind", "reply"), o.text("--key"), o.text("--body"), o.text("--message"))
	case "pull", "ack":
		result, followup, err = receive(s, c, parent, cmd, o)
	}
	if err == nil {
		err = save(dir, s)
	}
	if err == nil && rev(s) != before {
		err = progress(dir, s, display{})
	}
	return
}

// Storage accounting follows the historical JSON representation, with one
// space after commas and colons outside of strings.
func spaced(items any) string {
	data, _ := core.EncodeJSON(items, false)
	var result strings.Builder
	quoted, escaped := false, false
	for _, b := range data[:len(data)-1] {
		result.WriteByte(b)
		if escaped {
			escaped = false
			continue
		}
		switch b {
		case '\\':
			escaped = true
		case '"':
			quoted = !quoted
		case ',', ':':
			if !quoted {
				result.WriteByte(32)
			}
		}
	}
	return result.String()
}
func Store(s obj, side, kind, key, body, replyTo string) (obj, bool, error) {
	if key == "" || len(key) > 128 {
		return nil, false, errors.New("message key must contain 1 to 128 UTF-8 bytes")
	}
	if strings.TrimSpace(body) == "" || len(body) > 4096 {
		return nil, false, errors.New("message body must contain 1 to 4096 UTF-8 bytes")
	}
	item := obj{"sender": side, "kind": kind, "key": key, "body": body, "reply_to": replyTo, "attempt": s["attempt"], "assignment_id": object(s["worker"])["assignment_id"]}
	items, ok := s["inbox_messages"].([]any)
	if _, exists := s["inbox_messages"]; exists && !ok {
		return nil, false, errors.New("invalid inbox")
	}
	var original obj
	for _, v := range items {
		m := object(v)
		if m["sender"] == side && m["key"] == key && SameAssignment(s, m) {
			for field, value := range item {
				if old, ok := m[field]; ok && reflect.DeepEqual(old, value) {
					continue
				}
				if field == "body" && kind == "question" && strings.HasPrefix(key, "hook:question:") {
					old, e := core.DecodeJSON([]byte(str(m[field])))
					next, f := core.DecodeJSON([]byte(body))
					if e == nil && f == nil && reflect.DeepEqual(old, next) {
						continue
					}
				}
				return nil, false, errors.New("message key already belongs to different content")
			}
			return view(m), false, nil
		}
		if m["id"] == replyTo && original == nil {
			original = m
		}
	}
	if replyTo != "" {
		if original == nil {
			return nil, false, errors.New("question not found")
		}
		if original["sender"] == side || original["kind"] != "question" || !SameAssignment(s, original) {
			return nil, false, errors.New("reply must address a question from the current assignment")
		}
		if truth(original["answered_by"]) {
			return nil, false, errors.New("question already has an answer")
		}
	}
	if len(spaced(items))+len(body) > 1024*1024 {
		return nil, false, errors.New("session inbox storage is full")
	}
	id, err := core.UUID()
	if err != nil {
		return nil, false, err
	}
	item["id"], item["created_at"] = id, core.Timestamp()
	if replyTo != "" {
		original["answered_by"] = id
	}
	s["inbox_messages"] = append(items, item)
	return view(item), true, nil
}

func receive(s obj, c caller, parent, cmd string, o options) (any, bool, error) {
	now := time.Now()
	requested := o.text("--message")
	result := []obj{}
	for _, m := range received(s, c.side) {
		follow := m["delivery"] == "inbox"
		id := str(m["id"])
		if follow {
			id = str(m["token"])
		}
		if requested != id && (cmd == "ack" || requested != "") {
			continue
		}
		receipt := object(m["receipt"])
		acked := truth(m["acked"]) || m["outcome"] == "received"
		expiry := ParseTime(receipt["expires_at"])
		if cmd == "ack" {
			if receipt["principal"] != c.recipient || receipt["token"] != o.text("--token") {
				break
			}
			if !acked {
				if expiry.IsZero() {
					return nil, false, errors.New("invalid receipt expiry")
				}
				if !expiry.After(now) {
					return nil, false, errors.New("Receipt expired. Pull the message again.")
				}
				if follow {
					if err := acceptFollowup(s, m, parent, c); err != nil {
						return nil, false, err
					}
				} else {
					m["acked"] = true
				}
			}
			return view(m), follow, nil
		}
		if acked {
			continue
		}
		if receipt["principal"] == c.recipient && truth(receipt["expires_at"]) && expiry.IsZero() {
			return nil, false, errors.New("invalid receipt expiry")
		}
		if receipt["principal"] != c.recipient || !expiry.After(now) {
			token, err := core.UUID()
			if err != nil {
				return nil, false, err
			}
			receipt = obj{"principal": c.recipient, "token": token, "expires_at": stamp(now.Add(time.Minute))}
			m["receipt"] = receipt
		}
		entry := view(m)
		entry["receipt_token"] = receipt["token"]
		result = append(result, entry)
		if int64(len(result)) >= o.number("--limit", 20) {
			break
		}
	}
	if cmd == "ack" {
		return nil, false, errors.New("receipt does not match this message and session")
	}
	return result, false, nil
}
func acceptFollowup(s, m obj, parent string, c caller) error {
	if m["session_id"] != c.session || s["state"] != "waiting" {
		return errors.New("additional request does not match this waiting session")
	}
	if parent != "" {
		p, err := status(parent)
		if err != nil {
			return err
		}
		if !slices.Contains(states, str(p["state"])) || Terminal(p["state"]) {
			return errors.New("parent session must be active to receive an additional request")
		}
	}
	m["receipt_session"], m["received_at"], m["outcome"] = c.recipient, core.Timestamp(), "received"
	touch(s)
	s["state"], s["summary"], s["next_action"] = "running", "additional request received", "execute the received request"
	return nil
}
