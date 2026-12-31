package dispatch

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"rkit/internal/config"
	"rkit/internal/core"
	"rkit/internal/run"
	"strings"
	"time"
	"unicode/utf8"
)

func sessionKey() string { return core.Digest(os.Getenv("HERDR_SOCKET_PATH"))[:12] }
func watchPath(stem, ext string) string {
	return filepath.Join(core.StateRoot(), stem+"-"+sessionKey()+"."+ext)
}
func instant(t time.Time) string  { return t.UTC().Format("2006-01-02T15:04:05.999999999-07:00") }
func readInstant(v any) time.Time { t, _ := time.Parse(time.RFC3339Nano, core.Str(v)); return t }

func observeWorker(name string, seen, s object, now time.Time) (object, time.Time) {
	a, err := get("agent", name)
	seq := a["state_change_seq"]
	if err != nil || seq == nil {
		return nil, time.Time{}
	}
	since := readInstant(seen["since"])
	if since.IsZero() {
		since = readInstant(s["updated_at"])
		if since.IsZero() {
			since = now
		}
	} else if !reflect.DeepEqual(seen["seq"], seq) {
		since = now
	}
	return object{"seq": seq, "since": instant(since)}, since
}

func keepReason(s object, report bool, active, now time.Time, idle int) string {
	switch state := core.Str(s["state"]); state {
	case "completed":
		if !report {
			return "Pane kept. Missing report."
		}
		if run.PendingFollowup(s) {
			return "Pane kept. Awaiting follow-up delivery."
		}
	case "cancelled":
	default:
		return state + ". Pane kept."
	}
	last := readInstant(s["updated_at"])
	if last.IsZero() {
		return "Pane kept. Cannot read completion time."
	}
	if active.After(last) {
		last = active
	}
	if elapsed := now.Sub(last); elapsed < time.Duration(idle)*time.Minute {
		return fmt.Sprintf("Idle for %d minutes (close after %d)", max(0, elapsed/time.Minute), idle)
	}
	return ""
}

type reviewTimes map[string]map[string]time.Time

func (reviews reviewTimes) open(dir string) bool {
	child, err := run.Spec(dir)
	if err != nil {
		return false
	}
	parent, err := run.ParentDir(dir, child)
	if err != nil || parent == "" {
		return false
	}
	r, _ := run.Spec(parent)
	s, _ := run.Status(parent)
	trigger := core.Obj(r["trigger"])
	started := readInstant(r["created_at"])
	if trigger["type"] != "local.review" || started.IsZero() || !has(core.Str(s["state"]), "running", "queued", "blocked", "waiting") {
		return false
	}
	ledger := filepath.Dir(parent)
	if reviews[ledger] == nil {
		latest := map[string]time.Time{}
		entries, _ := os.ReadDir(ledger)
		for _, e := range entries {
			path := filepath.Join(ledger, e.Name())
			meta, _ := run.Spec(path)
			tr := core.Obj(meta["trigger"])
			if meta["mode"] != "coordination" || tr["type"] != "local.review" {
				continue
			}
			st, _ := run.Status(path)
			if st["state"] == "cancelled" {
				continue
			}
			branch := core.Str(tr["branch"])
			if at := readInstant(meta["created_at"]); at.After(latest[branch]) {
				latest[branch] = at
			}
		}
		reviews[ledger] = latest
	}
	return !reviews[ledger][core.Str(trigger["branch"])].After(started)
}

func timedWorker(roles, w object) bool {
	if lifecycle, ok := core.Obj(roles[core.Str(w["role"])])["lifecycle"].(string); ok {
		return lifecycle == "timed"
	}
	return !core.Truth(w["write"])
}

func reap(apply bool) (object, error) {
	listed, err := herdr("pane", "list")
	if err != nil {
		return nil, err
	}
	panes := map[string]object{}
	for _, v := range core.Array(listed["panes"]) {
		p := core.Obj(v)
		panes[core.Str(p["pane_id"])] = p
	}
	registry, _ := core.Object(filepath.Join(assetRoot(), config.Registry))
	idle := minutes("RKIT_WORKER_IDLE_MINUTES", 30, 7*24*60)
	now := time.Now()
	path := watchPath("reaper-seen", "json")
	seen, _ := core.Object(path)
	observed := object{}
	closed, candidates, kept := []object{}, []object{}, []object{}
	watching := map[string]bool{}
	reviews := reviewTimes{}
	for _, dir := range allRuns() {
		s, err := run.Status(dir)
		if err != nil {
			continue
		}
		w := core.Obj(s["worker"])
		name := core.Str(w["name"])
		live := panes[core.Str(w["pane_id"])]
		if name == "" || live["display_agent"] != "wk:"+name || live["terminal_id"] != recordedTerminal(w) {
			continue
		}
		entry := func(reason string) object { return object{"run_dir": dir, "name": name, "reason": reason} }
		if !timedWorker(core.Obj(registry["roles"]), w) {
			kept = append(kept, entry("Implementation panes close when the PR closes"))
			continue
		}
		observation, active := observeWorker(name, core.Obj(seen[dir]), s, now)
		if observation != nil {
			observed[dir] = observation
		}
		data, _ := os.ReadFile(filepath.Join(dir, "report.md"))
		report := utf8.Valid(data) && strings.TrimSpace(string(data)) != ""
		if reason := keepReason(s, report, active, now, idle); reason != "" {
			if s["state"] != "failed" && (s["state"] != "completed" || report) {
				watching[dir] = true
			}
			kept = append(kept, entry(reason))
			continue
		}
		watching[dir] = true
		if s["state"] == "completed" && keepReason(s, report, active, now, 24*60) != "" && reviews.open(dir) {
			kept = append(kept, entry("Review open. Keep the pane for 24 hours after last activity."))
			continue
		}
		states := []string{"idle", "done"}
		if !apply {
			if err := verifyPane(w, states); err != nil {
				kept = append(kept, entry(err.Error()))
			} else {
				candidates = append(candidates, entry(fmt.Sprintf("Idle for %d minutes", idle)))
			}
			continue
		}
		result, err := closeVerified(dir, fmt.Sprintf("Closed investigation pane after %d idle minutes", idle), "reaper", states, s)
		if err != nil {
			kept = append(kept, entry(err.Error()))
			continue
		}
		delete(watching, dir)
		delete(observed, dir)
		closed = append(closed, result)
	}
	if apply {
		if err := core.AtomicJSON(path, observed); err != nil {
			return nil, err
		}
	}
	stalled := detectStalls(panes, watching, apply)
	return object{"closed": closed, "candidates": candidates, "kept": kept, "stalled": stalled, "watching": len(watching)}, nil
}
