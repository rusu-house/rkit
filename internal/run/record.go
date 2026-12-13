package run

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"rkit/internal/core"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Keep unrecognized fields when updating a record written by another version.
// Decoding with UseNumber also preserves large identifiers across rewrites.
type obj = map[string]any

func object(v any) obj  { m, _ := v.(obj); return m }
func array(v any) []any { a, _ := v.([]any); return a }
func str(v any) string  { s, _ := v.(string); return s }
func number(v any, def int64) int64 {
	switch x := v.(type) {
	case int:
		return int64(x)
	case int64:
		return x
	case string:
		if n, e := strconv.ParseInt(strings.TrimSpace(x), 10, 64); e == nil {
			return n
		}
	case json.Number:
		if n, e := x.Int64(); e == nil {
			return n
		}
	}
	return def
}
func truth(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case obj:
		return len(x) > 0
	case json.Number:
		n, _ := x.Float64()
		return n != 0
	}
	return number(v, 1) != 0
}
func nullable(v any) any {
	if truth(v) {
		return v
	}
	return nil
}
func sorted[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
func clean(s string) string { return core.Sanitize(s, 1000) }
func mode(r obj) string {
	if s := str(r["mode"]); s != "" {
		return s
	}
	return "execution"
}
func readRun(dir string) (obj, error) { return readRecord(filepath.Join(dir, "run.json")) }
func status(dir string) (obj, error)  { return readRecord(filepath.Join(dir, "status.json")) }
func readRecord(path string) (obj, error) {
	record, err := core.Object(path)
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("%s: No such file or directory (os error 2)", path)
	}
	return record, err
}
func save(dir string, s obj) error { return core.AtomicJSON(filepath.Join(dir, "status.json"), s) }
func event(dir, kind, actor string, fields obj) error {
	return core.AppendEvent(dir, kind, actor, fields, 0666)
}
func lock(dir string) (*os.File, error) { return core.Lock(filepath.Join(dir, ".state.lock"), true) }
func regular(p string) bool             { st, err := os.Stat(p); return err == nil && st.Mode().IsRegular() }
func Resolve(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		a, _ := filepath.Abs(p)
		return a
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	var rest []string
	for {
		if p, e := filepath.EvalSymlinks(abs); e == nil {
			for i := len(rest) - 1; i >= 0; i-- {
				p = filepath.Join(p, rest[i])
			}
			return p
		}
		if filepath.Dir(abs) == abs {
			return path
		}
		rest = append(rest, filepath.Base(abs))
		abs = filepath.Dir(abs)
	}
}
func dirs(root string) []string {
	items, _ := os.ReadDir(root)
	var paths []string
	for _, d := range items {
		p := filepath.Join(root, d.Name())
		if s, e := os.Stat(p); e == nil && s.IsDir() {
			paths = append(paths, p)
		}
	}
	return paths
}
func stamp(at time.Time) string { return at.UTC().Format("2006-01-02T15:04:05-07:00") }
func ParseTime(v any) time.Time {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, str(v)); err == nil {
			return t
		}
	}
	return time.Time{}
}
func rev(s obj) int64     { return number(s["revision"], 0) }
func attempt(s obj) int64 { return number(s["attempt"], 0) }
func touch(s obj)         { s["revision"], s["updated_at"] = rev(s)+1, core.Timestamp() }

var states = []string{"queued", "running", "waiting", "blocked", "completed", "failed", "cancelled"}

func Terminal(state any) bool {
	return state == "completed" || state == "failed" || state == "cancelled"
}

func Init(dir string, o options) (bool, error) {
	return initRecord(dir, o, nil)
}

func initRecord(dir string, o options, policy obj) (bool, error) {
	trigger, err := core.DecodeJSON([]byte(o.get("--trigger-json", "{}")))
	if err != nil {
		return false, err
	}
	if plan, ok := object(trigger)["assessment"]; ok {
		if err := validatePlan(object(plan)); err != nil {
			return false, err
		}
		if strings.TrimSpace(o.text("--session-id")) == "" {
			return false, errors.New("Saving an assessment requires an owner session")
		}
	}
	cwd := o.text("--cwd")
	if o.has("--check") {
		if cwd == "" {
			return false, errors.New("Checks require a project directory")
		}
		cwd, err = filepath.Abs(cwd)
		if err != nil {
			return false, err
		}
		cwd = Resolve(cwd)
		if err := validateChecks(o.all("--check"), cwd, dir); err != nil {
			return false, err
		}
	}
	id, m := o.text("--run-id"), o.get("--mode", "execution")
	var parent, parentID any
	if o.has("--parent-run-dir") {
		parent = Resolve(core.ExpandHome(o.text("--parent-run-dir")))
	}
	ledger := filepath.Dir(filepath.Clean(dir))
	if err := core.PrivateDir(ledger); err != nil {
		return false, err
	}
	l, err := lock(ledger)
	if err != nil {
		return false, err
	}
	defer l.Close()
	old, runErr := readRun(dir)
	s, statusErr := status(dir)
	if runErr == nil && statusErr == nil && regular(filepath.Join(dir, "events.jsonl")) && regular(filepath.Join(dir, "progress.md")) {
		if old["run_id"] != id || s["run_id"] != id {
			return false, fmt.Errorf("Session directory %s belongs to another run_id", dir)
		}
		if o.has("--check") {
			existing := array(old["checks"])
			if len(existing) != len(o["--check"]) {
				return false, errors.New("Session has different required checks")
			}
			for i, check := range o["--check"] {
				if existing[i] != check || requiredCheck(policy, check) != requiredCheck(object(old["policy"]), check) {
					return false, errors.New("Session has different required checks")
				}
			}
		}
		var oldParent any
		if path := str(old["parent_run_dir"]); path != "" {
			oldParent = Resolve(path)
		}
		if mode(old) != m || oldParent != parent {
			return false, fmt.Errorf("Session directory %s has a different mode or parent", dir)
		}
		if parent != nil {
			err = ReconcileParent(dir)
		}
		return false, err
	}
	if parent != nil {
		p, e := checkParent(dir, m, str(parent), false)
		if e != nil {
			return false, e
		}
		parentID = p["run_id"]
	}
	if err := core.PrivateDir(dir); err != nil {
		return false, err
	}
	at := core.Timestamp()
	summary, action := "Worker not started", "start the assigned worker"
	if o.has("--check") {
		summary, action = "Checks registered", "run rkit session verify DIR to inspect checks"
	}
	if m == "coordination" {
		summary, action = "No child sessions registered", "create child sessions"
	}
	r := obj{"schema_version": 2, "run_id": id, "mode": m, "parent_run_dir": parent, "parent_run_id": parentID, "kind": o.text("--kind"), "objective": o.text("--objective"),
		"acceptance_criteria": o.all("--acceptance"), "cwd": cwd, "coordinator": obj{"pane_id": o.text("--coordinator-pane"), "session_id": o.text("--session-id")},
		"retry_policy": obj{"max_attempts": o.number("--max-attempts", 3)}, "trigger": trigger, "created_at": at}
	if o.has("--check") {
		r["checks"] = o.all("--check")
		if policy != nil {
			r["policy"] = policy
		}
	}
	s = obj{"schema_version": 2, "run_id": id, "state": "queued", "actor": "hook", "attempt": 0, "summary": summary, "next_action": action, "updated_at": at, "heartbeat_at": at, "lease_expires_at": nil, "lease_owner": nil, "lease_generation": 0, "revision": 0, "worker": nil, "attempts": []any{}}
	if m == "coordination" {
		s["children"] = obj{}
	}
	if r["kind"] == "task" && len(object(trigger)) == 0 {
		r["trigger"] = obj{"type": "task"}
	}
	if err := declareProofs(r, o); err != nil {
		return false, err
	}
	if err := core.AtomicJSON(filepath.Join(dir, "run.json"), r); err != nil {
		return false, err
	}
	if err := save(dir, s); err != nil {
		return false, err
	}
	if err := core.AtomicText(filepath.Join(dir, "events.jsonl"), nil); err != nil {
		return false, err
	}
	progress := fmt.Sprintf("# Progress\n\nRevision: 0\n\n## Done\n\n- Nothing yet.\n\n## Evidence\n\n- Session created.\n\n## Now\n\n- %s.\n\n## Blockers\n\n- None.\n\n## Decision needed\n\n- None.\n", action)
	if err := core.AtomicText(filepath.Join(dir, "progress.md"), []byte(progress)); err != nil {
		return false, err
	}
	if err := event(dir, "run.created", "hook", obj{"mode": m, "revision": 0, "state": "queued"}); err != nil {
		return false, err
	}
	if parent != nil {
		err = ReconcileParent(dir)
	}
	return true, err
}

type display struct {
	done, evidence, blockers []string
	decision                 string
}

func bullets(items []string, empty string) string {
	if len(items) == 0 {
		return "- " + empty
	}
	rows := make([]string, len(items))
	for i, item := range items {
		rows[i] = "- " + clean(item)
	}
	return strings.Join(rows, "\n")
}
func progress(dir string, s obj, d display) error {
	state, summary := str(s["state"]), str(s["summary"])
	if d.done == nil && Terminal(state) && summary != "" {
		d.done = []string{summary}
	}
	if d.blockers == nil && (state == "blocked" || state == "failed") && summary != "" {
		d.blockers = []string{summary}
	}
	if len(d.evidence) == 0 {
		d.evidence = []string{fmt.Sprintf("Transition revision %d is recorded in events.jsonl.", rev(s))}
	}
	next := clean(str(s["next_action"]))
	if d.decision == "" && state == "blocked" {
		d.decision = next
	}
	if d.decision == "" {
		d.decision = "None."
	}
	if next == "" {
		next = "No next action."
	}
	text := fmt.Sprintf("# Progress\n\nRevision: %d\n\nUpdated: %s  \nActor: %s  \nState: %s\n\n## Done\n\n%s\n\n## Evidence\n\n%s\n\n## Now\n\n- %s\n\n## Blockers\n\n%s\n\n## Decision needed\n\n- %s\n", rev(s), str(s["updated_at"]), clean(str(s["actor"])), state, bullets(d.done, "Nothing new."), bullets(d.evidence, "No new evidence."), next, bullets(d.blockers, "None."), clean(d.decision))
	return core.AtomicText(filepath.Join(dir, "progress.md"), []byte(text))
}

func SameAssignment(s, m obj) bool {
	return reflect.DeepEqual(m["attempt"], s["attempt"]) && reflect.DeepEqual(m["assignment_id"], object(s["worker"])["assignment_id"])
}
func saveSettled(dir string, s obj, actor string) error {
	value, exists := s["stalled"]
	if !exists {
		return save(dir, s)
	}
	stall := object(value)
	if stall["kind"] == "unanswered" && !Terminal(s["state"]) {
		for _, v := range array(s["inbox_messages"]) {
			m := object(v)
			if m["sender"] == "worker" && m["kind"] == "question" && !truth(m["answered_by"]) && SameAssignment(s, m) {
				return save(dir, s)
			}
		}
	}
	delete(s, "stalled")
	if err := save(dir, s); err != nil {
		return err
	}
	var minutes any
	if t := ParseTime(stall["since"]); !t.IsZero() {
		minutes = max(0, int64(time.Since(t)/time.Minute))
	}
	return event(dir, "watch.recovered", actor, obj{"kind": stall["kind"], "since": stall["since"], "minutes": minutes, "state": s["state"], "revision": s["revision"]})
}

func RepoKey(owner, name string) string {
	return owner + "-" + name + "-" + digest(owner + "/" + name)[:8]
}
func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
