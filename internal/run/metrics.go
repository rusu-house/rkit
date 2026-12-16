package run

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"rkit/internal/core"
	"strconv"
	"strings"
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
	guard, err := lock(dir)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	s, err := Status(dir)
	if err != nil {
		return nil, err
	}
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

// NativeMetrics returns numeric observations only, never CLI output.
func NativeMetrics(dir string) map[string]any {
	m := measure(nil, nil, events(dir))
	return object{"native_duration_ms": m["native_duration_ms"], "native_calls": m["native_calls"], "native_tokens": m["native_tokens"], "native_cost_usd": m["native_cost_usd"]}
}

func measure(r, s object, log []object) object {
	m := object{"state": s["state"], "outcome": nil, "first_pass": nil, "interventions": nil, "human_seconds": nil, "review_rounds": nil, "tokens": nil, "cost_usd": nil, "elapsed_seconds": nil, "recovered": nil, "native_tokens": nil, "native_cost_usd": nil, "native_calls": 0}
	if Terminal(s["state"]) {
		start, end := ParseTime(r["created_at"]), ParseTime(s["updated_at"])
		if !start.IsZero() && !end.Before(start) {
			m["elapsed_seconds"] = end.Sub(start).Seconds()
		}
	}
	first := map[string]object{}
	var tokens, duration int64
	knownTime := true
	var cost float64
	calls := 0
	knownTokens, knownCost := true, true
	retries := map[string]bool{}
	var recoveries, failures, reuses int
	for _, e := range log {
		switch e["type"] {
		case "task.audit":
			m["outcome"] = e["outcome"]
			m["outcome_source"] = "audit"
		case "task.measured":
			if core.Obj(e["totals"])["outcome"] != nil && m["outcome_source"] != "audit" {
				m["outcome_source"] = "reported"
			}
			for k, v := range core.Obj(e["totals"]) {
				if k == "outcome" && m["outcome_source"] == "audit" {
					continue
				}
				switch k {
				case "outcome", "interventions", "human_seconds", "review_rounds", "tokens", "cost_usd":
					m[k] = v
				}
			}
		case "native.recovery":
			switch e["result"] {
			case "recovered":
				recoveries++
			case "failed":
				failures++
			case "reused":
				reuses++
			}
		case "native.usage":
			calls++
			if n := core.Int(e["duration_ms"], -1); n >= 0 && n <= math.MaxInt64-duration {
				duration += n
			} else {
				knownTime = false
			}
			if n := core.Int(e["tokens"], -1); n >= 0 && n <= math.MaxInt64-tokens {
				tokens += n
			} else {
				knownTokens = false
			}
			if n, ok := amount(e["cost_usd"]); ok {
				cost += n
			} else {
				knownCost = false
			}
		case "session.check":
			key := core.Str(e["command"])
			v := core.Obj(e["result"])
			if _, recovering := retries[key]; recovering || v["retry"] == true {
				retries[key] = v["state"] == "passed"
			}
			if first[key] == nil || first[key]["state"] == "running" && first[key]["started_revision"] == v["started_revision"] {
				first[key] = v
			}
		}
	}
	m["worker_recoveries"], m["worker_recovery_failures"], m["worker_reuses"] = recoveries, failures, reuses
	m["native_calls"] = calls
	m["native_duration_ms"] = nil
	if calls > 0 && knownTime {
		m["native_duration_ms"] = duration
	}
	if calls > 0 && knownTokens {
		m["native_tokens"] = tokens
	}
	if calls > 0 && knownCost {
		m["native_cost_usd"] = cost
	}
	if len(retries) > 0 && Terminal(s["state"]) {
		m["recovered"] = s["state"] == "completed"
		for _, passed := range retries {
			if !passed {
				m["recovered"] = false
			}
		}
	}
	// A first pass means all mandatory checks passed on the same snapshot
	// on their first attempt, not just that the very first command succeeded.
	total, passed := 0, 0
	snapshot := ""
	for _, raw := range core.Array(r["checks"]) {
		key := core.Str(raw)
		if !requiredCheck(core.Obj(r["policy"]), key) {
			continue
		}
		total++
		v := first[key]
		if v["state"] == "failed" {
			m["first_pass"] = false
		}
		if v["state"] != "passed" || core.Str(v["fingerprint"]) == "" || !validComparison(r, s, key, core.Str(v["fingerprint"]), v) {
			continue
		}
		if snapshot != "" && snapshot != core.Str(v["fingerprint"]) {
			m["first_pass"] = false
		}
		snapshot = core.Str(v["fingerprint"])
		passed++
	}
	if total > 0 && passed == total && m["first_pass"] == nil {
		m["first_pass"] = true
	}
	if s["state"] == "completed" && len(core.Obj(r["proofs"])) > 0 {
		m["task_checks_passed"] = true
		for key := range core.Obj(r["proofs"]) {
			if !currentPass(r, s, key, core.Str(s["verified_snapshot"])) || s["verified_snapshot"] == nil {
				m["task_checks_passed"] = false
			}
		}
	}
	return m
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
