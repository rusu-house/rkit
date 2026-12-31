package run

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"rkit/internal/core"
	"strings"
	"time"
)

// Keep unrecognized fields when updating a record written by another version.
// Decoding with UseNumber also preserves large identifiers across rewrites.
type object = map[string]any

func nullable(v any) any {
	if core.Truth(v) {
		return v
	}
	return nil
}
func clean(s string) string { return core.Sanitize(s, 1000) }
func mode(r object) string {
	if s := core.Str(r["mode"]); s != "" {
		return s
	}
	return "execution"
}

func Spec(dir string) (object, error)   { return core.Object(filepath.Join(dir, "run.json")) }
func Status(dir string) (object, error) { return core.Object(filepath.Join(dir, "status.json")) }
func save(dir string, s object) error   { return core.AtomicJSON(filepath.Join(dir, "status.json"), s) }

func event(dir, kind, actor string, fields object) error {
	return core.AppendEvent(dir, kind, actor, fields, 0666)
}

func lock(dir string) (*os.File, error) { return core.Lock(filepath.Join(dir, ".state.lock"), true) }

// readRecord reads the request first. Callers doing a read-modify-write
// must hold the state lock for the whole operation.
func readRecord(dir string) (spec, status object, err error) {
	spec, err = Spec(dir)
	if err != nil {
		return nil, nil, err
	}
	status, err = Status(dir)
	return spec, status, err
}

// LockStatus returns the latest status and the lock protecting it.
// On success the caller must close the lock before reconciling the parent.
func LockStatus(dir string) (object, *os.File, error) {
	guard, err := lock(dir)
	if err != nil {
		return nil, nil, err
	}
	s, err := Status(dir)
	if err != nil {
		guard.Close()
		return nil, nil, err
	}
	return s, guard, nil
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
		if t, err := time.Parse(layout, core.Str(v)); err == nil {
			return t
		}
	}
	return time.Time{}
}
func rev(s object) int64     { return core.Int(s["revision"], 0) }
func attempt(s object) int64 { return core.Int(s["attempt"], 0) }
func touch(s object)         { s["revision"], s["updated_at"] = rev(s)+1, core.Timestamp() }

var states = []string{"queued", "running", "waiting", "blocked", "completed", "failed", "cancelled"}

func Terminal(state any) bool {
	return state == "completed" || state == "failed" || state == "cancelled"
}

func Init(dir string, o options) (bool, error) {
	return initRecord(dir, o, nil)
}

func initRecord(dir string, o options, policy object) (bool, error) {
	trigger, cwd, err := validateInit(dir, o)
	if err != nil {
		return false, err
	}
	var parent any
	if o.has("--parent-run-dir") {
		parent = core.RealPath(core.ExpandHome(o.text("--parent-run-dir")))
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
	created, err := needsInit(dir, o, policy, parent)
	if err != nil {
		return false, err
	}
	if created {
		var parentID any
		if parent != nil {
			p, err := checkParent(dir, o.get("--mode", "execution"), core.Str(parent), false)
			if err != nil {
				return false, err
			}
			parentID = p["run_id"]
		}
		r := newSpec(o, policy, trigger, cwd)
		r["parent_run_dir"], r["parent_run_id"] = parent, parentID
		if err := declareProofs(r, o); err != nil {
			return false, err
		}
		if err := createRecord(dir, r); err != nil {
			return false, err
		}
	}
	if parent != nil {
		err = ReconcileParent(dir)
	}
	return created, err
}

// needsInit is called with the ledger locked. Existing records are
// idempotent only for a matching request, including on a partial write.
func needsInit(dir string, o options, policy object, parent any) (bool, error) {
	old, runErr := Spec(dir)
	if runErr != nil && !os.IsNotExist(runErr) {
		return false, runErr
	}
	s, statusErr := Status(dir)
	if runErr == nil {
		if err := sameRecord(dir, o, policy, parent, old, s); err != nil {
			return false, err
		}
	}
	events, eventErr := os.Lstat(filepath.Join(dir, "events.jsonl"))
	progress, progressErr := os.Lstat(filepath.Join(dir, "progress.md"))
	regularEvents := eventErr == nil && events.Mode().IsRegular()
	regularProgress := progressErr == nil && progress.Mode().IsRegular()
	if runErr == nil && statusErr == nil && regularEvents && regularProgress {
		return false, nil
	}
	if statusErr != nil && !os.IsNotExist(statusErr) {
		return false, statusErr
	}
	// createRecord writes an empty event file before progress.md. Only
	// this initial prefix is safe to retry. Missing status is not proof
	// that a session never ran.
	emptyEvents := os.IsNotExist(eventErr) || regularEvents && events.Size() == 0
	initial := s == nil || runErr == nil && rev(s) == 0 && s["state"] == "queued"
	if !initial || !emptyEvents || !os.IsNotExist(progressErr) {
		return false, errors.New("Incomplete session with existing progress. Restore the missing records before retrying")
	}
	return true, nil
}

func validateInit(dir string, o options) (trigger any, cwd string, err error) {
	if err := validateNotes(o); err != nil {
		return nil, "", err
	}
	trigger, err = core.DecodeJSON([]byte(o.get("--trigger-json", "{}")))
	if err != nil {
		return nil, "", err
	}
	if plan, ok := core.Obj(trigger)["assessment"]; ok {
		if err := validatePlan(core.Obj(plan)); err != nil {
			return nil, "", err
		}
		if strings.TrimSpace(o.text("--session-id")) == "" {
			return nil, "", errors.New("Saving an assessment requires an owner session")
		}
	}
	cwd = o.text("--cwd")
	if !o.has("--check") {
		return trigger, cwd, nil
	}
	if cwd == "" {
		return nil, "", errors.New("Checks require a project directory")
	}
	if cwd, err = filepath.Abs(cwd); err != nil {
		return nil, "", err
	}
	cwd = core.RealPath(cwd)
	return trigger, cwd, validateChecks(o.all("--check"), cwd, dir)
}

// sameRecord lets a repeated init succeed only for the same request.
func sameRecord(dir string, o options, policy object, parent any, r, s object) error {
	id := o.text("--run-id")
	if r["run_id"] != id || s != nil && s["run_id"] != id {
		return fmt.Errorf("Session directory %s belongs to another run_id", dir)
	}
	if err := MatchTask(r, o); err != nil {
		return err
	}
	if o.has("--check") || r["checks"] != nil {
		existing := core.Array(r["checks"])
		if len(existing) != len(o["--check"]) {
			return errors.New("Session has different required checks")
		}
		for i, check := range o["--check"] {
			if existing[i] != check || requiredCheck(policy, check) != requiredCheck(core.Obj(r["policy"]), check) {
				return errors.New("Session has different required checks")
			}
		}
	}
	var saved any
	if path := core.Str(r["parent_run_dir"]); path != "" {
		saved = core.RealPath(path)
	}
	if mode(r) != o.get("--mode", "execution") || saved != parent {
		return fmt.Errorf("Session directory %s has a different mode or parent", dir)
	}
	return nil
}

func newSpec(o options, policy object, trigger any, cwd string) object {
	r := object{"schema_version": 2, "run_id": o.text("--run-id"), "mode": o.get("--mode", "execution"), "kind": o.text("--kind"), "objective": o.text("--objective"),
		"acceptance_criteria": o.all("--acceptance"), "cwd": cwd, "coordinator": object{"pane_id": o.text("--coordinator-pane"), "session_id": o.text("--session-id")},
		"retry_policy": object{"max_attempts": o.number("--max-attempts", 3)}, "trigger": trigger, "created_at": core.Timestamp()}
	saveNotes(r, o)
	if o.has("--check") {
		r["checks"] = o.all("--check")
		if policy != nil {
			r["policy"] = policy
		}
	}
	return r
}

func createRecord(dir string, r object) error {
	if err := core.PrivateDir(dir); err != nil {
		return err
	}
	at := r["created_at"]
	s := object{"schema_version": 2, "run_id": r["run_id"], "state": "queued", "actor": "hook", "attempt": 0, "updated_at": at, "heartbeat_at": at, "lease_expires_at": nil, "lease_owner": nil, "lease_generation": 0, "revision": 0, "worker": nil, "attempts": []any{}}
	switch {
	case r["mode"] == "coordination":
		s["summary"], s["next_action"] = "No child sessions registered", "create child sessions"
		s["children"] = object{}
	case r["checks"] != nil:
		s["summary"], s["next_action"] = "Checks registered", "run rkit session verify DIR to inspect checks"
	case r["kind"] == "task":
		s["summary"], s["next_action"] = "Task recorded", "review the objective and acceptance criteria in run.json"
	default:
		s["summary"], s["next_action"] = "Worker not started", "start the assigned worker"
	}
	if err := core.AtomicJSON(filepath.Join(dir, "run.json"), r); err != nil {
		return err
	}
	if err := save(dir, s); err != nil {
		return err
	}
	if err := core.AtomicText(filepath.Join(dir, "events.jsonl"), nil); err != nil {
		return err
	}
	progress := fmt.Sprintf("# Progress\n\nRevision: 0\n\n## Done\n\n- Nothing yet.\n\n## Evidence\n\n- Session created.\n\n## Now\n\n- %s.\n\n## Blockers\n\n- None.\n\n## Decision needed\n\n- None.\n", s["next_action"])
	if err := core.AtomicText(filepath.Join(dir, "progress.md"), []byte(progress)); err != nil {
		return err
	}
	return event(dir, "run.created", "hook", object{"mode": r["mode"], "revision": 0, "state": "queued"})
}

type display struct {
	done, evidence, blockers []string
	decision                 string
}

func checkpointItems(items []string) []any {
	out := make([]any, len(items))
	for i, item := range items {
		out[i] = clean(item)
	}
	return out
}

// Historical context only. A checkpoint is never a verification record,
// a current blocker or permission to act.
func previousCheckpoint(s object) string {
	c := core.Obj(s["last_checkpoint"])
	if c == nil || rev(c) >= rev(s) || attempt(c) != attempt(s) {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n## Previous checkpoint (revision %d)\n\n%s\n", rev(c), clean(core.Str(c["summary"])))
	for _, key := range []string{"done", "evidence", "blockers"} {
		for _, v := range core.Array(c[key]) {
			fmt.Fprintf(&b, "- %s: %s\n", key, clean(core.Str(v)))
		}
	}
	if decision := core.Str(c["decision_needed"]); decision != "" {
		fmt.Fprintf(&b, "- decision requested: %s\n", clean(decision))
	}
	return b.String()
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
func progress(dir string, s object, d display) error {
	state, summary := core.Str(s["state"]), core.Str(s["summary"])
	// A refresh can rewrite progress.md without advancing the revision.
	// In that case render the current note, not an empty transition.
	if c := core.Obj(s["last_checkpoint"]); c != nil && rev(c) == rev(s) && attempt(c) == attempt(s) {
		d = display{done: paths(c["done"]), evidence: paths(c["evidence"]),
			blockers: paths(c["blockers"]), decision: core.Str(c["decision_needed"])}
	}
	if d.done == nil && Terminal(state) && summary != "" {
		d.done = []string{summary}
	}
	if d.blockers == nil && (state == "blocked" || state == "failed") && summary != "" {
		d.blockers = []string{summary}
	}
	if len(d.evidence) == 0 {
		d.evidence = []string{fmt.Sprintf("Transition revision %d is recorded in events.jsonl.", rev(s))}
	}
	next := clean(core.Str(s["next_action"]))
	if d.decision == "" && state == "blocked" {
		d.decision = next
	}
	if d.decision == "" {
		d.decision = "None."
	}
	if next == "" {
		next = "No next action."
	}
	if summary != "" && !Terminal(state) && summary != next {
		next = clean(summary) + "\n- " + next
	}
	text := fmt.Sprintf("# Progress\n\nRevision: %d\n\nUpdated: %s  \nActor: %s  \nState: %s\n\n## Done\n\n%s\n\n## Evidence\n\n%s\n\n## Now\n\n- %s\n\n## Blockers\n\n%s\n\n## Decision needed\n\n- %s\n", rev(s), core.Str(s["updated_at"]), clean(core.Str(s["actor"])), state, bullets(d.done, "Nothing new."), bullets(d.evidence, "No new evidence."), next, bullets(d.blockers, "None."), clean(d.decision))
	return core.AtomicText(filepath.Join(dir, "progress.md"), []byte(text+previousCheckpoint(s)))
}

func SameAssignment(s, m object) bool {
	return reflect.DeepEqual(m["attempt"], s["attempt"]) && reflect.DeepEqual(m["assignment_id"], core.Obj(s["worker"])["assignment_id"])
}
func saveSettled(dir string, s object, actor string) error {
	value, exists := s["stalled"]
	if !exists {
		return save(dir, s)
	}
	stall := core.Obj(value)
	if stall["kind"] == "unanswered" && !Terminal(s["state"]) {
		for _, v := range core.Array(s["inbox_messages"]) {
			m := core.Obj(v)
			if m["sender"] == "worker" && m["kind"] == "question" && !core.Truth(m["answered_by"]) && SameAssignment(s, m) {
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
	return event(dir, "watch.recovered", actor, object{"kind": stall["kind"], "since": stall["since"], "minutes": minutes, "state": s["state"], "revision": s["revision"]})
}

// RepoKey keeps repositories such as a-b/c and a/b-c in distinct ledgers.
func RepoKey(repo string) string {
	return strings.ReplaceAll(repo, "/", "-") + "-" + core.Digest(repo)[:8]
}

// RepoDir locates the shared review and CI records for an owner/repo pair.
func RepoDir(repo string) string {
	if repo == "" {
		return ""
	}
	return filepath.Join(core.StateRoot(), "runs", RepoKey(repo))
}
