package run

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	"rkit/internal/core"
)

// A delivery verification session is not a second user task.
func measuredTask(r object) bool {
	return r["kind"] == "task" && !core.Truth(r["parent_run_dir"]) && core.Obj(r["trigger"])["type"] != "delivery.checks"
}

func amount(v any) (float64, bool) {
	n, e := strconv.ParseFloat(fmt.Sprint(v), 64)
	return n, e == nil && n >= 0 && n <= 1e9 && !math.IsNaN(n)
}

func metrics(dir string, o options) (object, error) {
	r, err := Spec(dir)
	if err != nil {
		return nil, err
	}
	s, guard, err := LockStatus(dir)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	if r["run_id"] != s["run_id"] {
		return nil, ErrRevisionChanged
	}
	if len(o) > 0 {
		if err = coordinatorOnly(); err != nil {
			return nil, err
		}
		if !measuredTask(r) || !Terminal(s["state"]) {
			return nil, errors.New("Record independent measurements after a task closes")
		}
		data := object{}
		for flag, list := range o {
			if len(list) != 1 {
				return nil, errors.New("Specify each total once")
			}
			k := strings.ReplaceAll(strings.TrimPrefix(flag, "--"), "-", "_")
			value := list[0]
			switch k {
			case "outcome":
				if value != "correct" && value != "incorrect" {
					return nil, errors.New("Expected correct or incorrect")
				}
				data[k] = value
			case "cost_usd":
				n, ok := amount(value)
				if !ok {
					return nil, errors.New("Expected a nonnegative USD amount")
				}
				data[k] = n
			case "interventions", "human_seconds", "tokens", "review_rounds":
				n, e := strconv.ParseUint(value, 10, 52)
				if e != nil {
					return nil, errors.New("Expected a nonnegative integer")
				}
				data[k] = int64(n)
			default:
				return nil, errors.New("Unknown measurement")
			}
		}
		if err = event(dir, "task.measured", "coordinator", object{"totals": data}); err != nil {
			return nil, err
		}
	}
	m := measure(r, s, events(dir))
	if core.Obj(r["trigger"])["type"] == "local.review" {
		coverage, err := core.Object(filepath.Join(dir, "artifacts", "rereview.json"))
		rounds := int64(0)
		if err == nil {
			for _, raw := range core.Array(coverage["requests"]) {
				rounds = max(rounds, core.Int(core.Obj(raw)["round"], 0))
			}
		}
		if rounds > 0 || s["state"] == "completed" {
			m["review_rounds"] = max(rounds, int64(1))
		}
	}
	return m, nil
}

func measure(r, s object, log []object) object {
	m := object{"state": s["state"], "outcome": nil, "interventions": nil, "human_seconds": nil, "review_rounds": nil, "tokens": nil, "cost_usd": nil, "elapsed_seconds": nil}
	if Terminal(s["state"]) {
		start, end := ParseTime(r["created_at"]), ParseTime(s["updated_at"])
		if !start.IsZero() && !end.Before(start) {
			m["elapsed_seconds"] = end.Sub(start).Seconds()
		}
	}
	var native NativeUsage
	checks := checkHistory{first: map[string]object{}, retried: map[string]bool{}}
	recovery := map[string]int{}
	for _, e := range log {
		native.observe(e)
		switch e["type"] {
		case "task.audit":
			m["outcome"] = e["outcome"]
			m["outcome_source"] = "audit"
		case "task.measured":
			reportedTotals(m, core.Obj(e["totals"]))
		case "native.recovery":
			recovery[core.Str(e["result"])]++
		case "session.check":
			checks.add(core.Str(e["command"]), core.Obj(e["result"]))
		}
	}
	m["worker_recoveries"], m["worker_recovery_failures"], m["worker_reuses"] = recovery["recovered"], recovery["failed"], recovery["reused"]
	native.report(m)
	m["recovered"] = checks.recovered(s["state"])
	m["first_pass"] = checks.firstPass(r, s)
	if s["state"] == "completed" && len(core.Obj(r["proofs"])) > 0 {
		m["task_checks_passed"] = s["verified_snapshot"] != nil
		for key := range core.Obj(r["proofs"]) {
			if !inspectCheck(r, s, key, core.Str(s["verified_snapshot"])).passed() {
				m["task_checks_passed"] = false
			}
		}
	}
	return m
}

// reportedTotals never replaces the outcome of an independent audit.
func reportedTotals(m, totals object) {
	audited := m["outcome_source"] == "audit"
	if totals["outcome"] != nil && !audited {
		m["outcome_source"] = "reported"
	}
	for k, v := range totals {
		switch k {
		case "outcome":
			if !audited {
				m[k] = v
			}
		case "interventions", "human_seconds", "review_rounds", "tokens", "cost_usd":
			m[k] = v
		}
	}
}

// NativeUsage reports a total only when every call supplied a usable value.
type NativeUsage struct {
	Calls                                int
	duration, tokens                     int64
	cost                                 float64
	partialTime, partialTokens, unpriced bool
}

// ExecUsage reads usage events without computing unrelated task metrics.
func ExecUsage(dir string) NativeUsage {
	var usage NativeUsage
	for _, event := range events(dir) {
		usage.observe(event)
	}
	return usage
}

func (u *NativeUsage) observe(e object) {
	if e["type"] != "native.usage" {
		return
	}
	u.Calls++
	sum := func(total *int64, field string) bool {
		n := core.Int(e[field], -1)
		if n < 0 || n > math.MaxInt64-*total {
			return false
		}
		*total += n
		return true
	}
	if !sum(&u.duration, "duration_ms") {
		u.partialTime = true
	}
	if !sum(&u.tokens, "tokens") {
		u.partialTokens = true
	}
	if n, ok := amount(e["cost_usd"]); ok {
		u.cost += n
	} else {
		u.unpriced = true
	}
}

func (u NativeUsage) DurationMS() (int64, bool) {
	return u.duration, u.Calls > 0 && !u.partialTime
}

func (u NativeUsage) Tokens() (int64, bool) {
	return u.tokens, u.Calls > 0 && !u.partialTokens
}

func (u NativeUsage) CostUSD() (float64, bool) {
	return u.cost, u.Calls > 0 && !u.unpriced
}

func (u NativeUsage) report(m object) {
	m["native_calls"], m["native_duration_ms"], m["native_tokens"], m["native_cost_usd"] = u.Calls, nil, nil, nil
	if n, ok := u.DurationMS(); ok {
		m["native_duration_ms"] = n
	}
	if n, ok := u.Tokens(); ok {
		m["native_tokens"] = n
	}
	if n, ok := u.CostUSD(); ok {
		m["native_cost_usd"] = n
	}
}

type checkHistory struct {
	first   map[string]object
	retried map[string]bool
}

func (h checkHistory) add(key string, result object) {
	if _, recovering := h.retried[key]; recovering || result["retry"] == true {
		h.retried[key] = result["state"] == "passed"
	}
	first := h.first[key]
	if first == nil || first["state"] == "running" && first["started_revision"] == result["started_revision"] {
		h.first[key] = result
	}
}

func (h checkHistory) recovered(state any) any {
	if len(h.retried) == 0 || !Terminal(state) {
		return nil
	}
	for _, passed := range h.retried {
		if !passed {
			return false
		}
	}
	return state == "completed"
}

// A first pass means all mandatory checks passed on the same snapshot
// on their first attempt, not just that the very first command succeeded.
func (h checkHistory) firstPass(r, s object) any {
	total, passed, clean, snapshot := 0, 0, true, ""
	for _, raw := range core.Array(r["checks"]) {
		key := core.Str(raw)
		if !requiredCheck(core.Obj(r["policy"]), key) {
			continue
		}
		total++
		v := h.first[key]
		fingerprint := core.Str(v["fingerprint"])
		if v["state"] == "failed" {
			clean = false
		}
		if v["state"] != "passed" || fingerprint == "" || !validComparison(r, s, key, fingerprint, v) {
			continue
		}
		if snapshot != "" && snapshot != fingerprint {
			clean = false
		}
		snapshot = fingerprint
		passed++
	}
	if !clean {
		return false
	}
	if total > 0 && passed == total {
		return true
	}
	return nil
}

type fraction struct{ yes, n int }

func (f *fraction) add(v bool) {
	f.n++
	if v {
		f.yes++
	}
}
func (f fraction) report() object {
	out := object{"count": f.yes, "observed": f.n, "rate": nil}
	if f.n > 0 {
		out["rate"] = float64(f.yes) / float64(f.n)
	}
	return out
}

type taskTotals struct {
	worker                                              fraction
	reused, audited                                     int
	total, closed, completed, proofs, priced, successes int
	cost                                                float64
	correct, unattended, falseDone, first, recovery     fraction
}

func (t *taskTotals) add(m object) {
	t.total++
	if m["outcome_source"] == "audit" {
		t.audited++
	}
	t.reused += int(core.Int(m["worker_reuses"], 0))
	t.worker.yes += int(core.Int(m["worker_recoveries"], 0))
	t.worker.n += int(core.Int(m["worker_recoveries"], 0) + core.Int(m["worker_recovery_failures"], 0))
	if v, ok := m["first_pass"].(bool); ok {
		t.first.add(v)
	}
	if v, ok := m["recovered"].(bool); ok {
		t.recovery.add(v)
	}
	if !Terminal(m["state"]) {
		return
	}
	t.closed++
	done := m["state"] == "completed"
	if done {
		t.completed++
	}
	if m["task_checks_passed"] == true {
		t.proofs++
	}
	if done && m["outcome"] != "correct" && m["outcome"] != "incorrect" {
		return
	}
	pass := done && m["outcome"] == "correct"
	t.correct.add(pass)
	if done {
		t.falseDone.add(!pass)
	}
	if n := core.Int(m["interventions"], -1); n >= 0 {
		t.unattended.add(pass && n == 0)
	}
	if cost, ok := amount(m["cost_usd"]); ok {
		t.priced++
		t.cost += cost
		if pass {
			t.successes++
		}
	}
}
func (t taskTotals) report() object {
	var unit any
	if t.successes > 0 && t.priced == t.closed {
		unit = t.cost / float64(t.successes)
	}
	return object{"worker_recovery": t.worker.report(), "worker_reuses": t.reused, "audited": t.audited, "started": t.total, "closed": t.closed, "completed": t.completed, "task_checks_passed": t.proofs,
		"correct": t.correct.report(), "unattended_correct": t.unattended.report(), "false_completion": t.falseDone.report(),
		"first_pass": t.first.report(), "check_recovery": t.recovery.report(), "priced_and_graded": t.priced, "usd_per_success": unit}
}
