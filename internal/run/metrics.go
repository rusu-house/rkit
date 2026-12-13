package run

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"rkit/internal/core"
	"strconv"
	"strings"
)

// A delivery verification session is not a second user task.
func measuredTask(r, s obj) bool {
	trigger := object(r["trigger"])
	if r["kind"] != "task" || truth(r["parent_run_dir"]) || trigger["type"] == "delivery.checks" {
		return false
	}
	if r["delivery_tag_supported"] != true && s["verified_snapshot"] == nil && r["proofs"] == nil && len(array(r["acceptance_criteria"])) == 0 && trigger != nil && len(trigger) == 0 && s["state"] == "completed" {
		head, ok := strings.CutPrefix(str(r["objective"]), "Verify ")
		if ok && (len(head) == 40 || len(head) == 64) && s["summary"] == "Delivery checks passed for "+head {
			if _, err := hex.DecodeString(head); err == nil && len(array(r["checks"])) > 0 {
				// Legacy delivery always executed at least one successful check.
				for _, v := range object(s["verification"]) {
					if object(v)["state"] == "passed" {
						return false
					}
				}
			}
		}
	}
	return true
}

func amount(v any) (float64, bool) {
	n, e := strconv.ParseFloat(fmt.Sprint(v), 64)
	return n, e == nil && n >= 0 && n <= 1e9 && !math.IsNaN(n)
}

func metrics(dir string, o options) (obj, error) {
	r, err := readRun(dir)
	if err != nil {
		return nil, err
	}
	guard, err := lock(dir)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	s, err := status(dir)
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
		if !measuredTask(r, s) || !Terminal(s["state"]) {
			return nil, errors.New("Record independent measurements after a task closes")
		}
		data := obj{}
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
		if err = event(dir, "task.measured", "coordinator", obj{"totals": data}); err != nil {
			return nil, err
		}
	}
	m := measure(r, s, events(dir))
	if object(r["trigger"])["type"] == "local.review" {
		coverage, err := core.Object(filepath.Join(dir, "artifacts", "rereview.json"))
		rounds := int64(0)
		if err == nil {
			for _, raw := range array(coverage["requests"]) {
				rounds = max(rounds, number(object(raw)["round"], 0))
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
	return obj{"native_duration_ms": m["native_duration_ms"], "native_calls": m["native_calls"], "native_tokens": m["native_tokens"], "native_cost_usd": m["native_cost_usd"]}
}

func measure(r, s obj, log []obj) obj {
	m := obj{"state": s["state"], "outcome": nil, "first_pass": nil, "interventions": nil, "human_seconds": nil, "review_rounds": nil, "tokens": nil, "cost_usd": nil, "elapsed_seconds": nil, "recovered": nil, "native_tokens": nil, "native_cost_usd": nil, "native_calls": 0}
	if Terminal(s["state"]) {
		start, end := ParseTime(r["created_at"]), ParseTime(s["updated_at"])
		if !start.IsZero() && !end.Before(start) {
			m["elapsed_seconds"] = end.Sub(start).Seconds()
		}
	}
	first := map[string]obj{}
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
			if object(e["totals"])["outcome"] != nil && m["outcome_source"] != "audit" {
				m["outcome_source"] = "reported"
			}
			for k, v := range object(e["totals"]) {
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
			if n := number(e["duration_ms"], -1); n >= 0 && n <= math.MaxInt64-duration {
				duration += n
			} else {
				knownTime = false
			}
			if n := number(e["tokens"], -1); n >= 0 && n <= math.MaxInt64-tokens {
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
			key := str(e["command"])
			v := object(e["result"])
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
	for _, raw := range array(r["checks"]) {
		key := str(raw)
		if !requiredCheck(object(r["policy"]), key) {
			continue
		}
		total++
		v := first[key]
		if v["state"] == "failed" {
			m["first_pass"] = false
		}
		if v["state"] != "passed" || str(v["fingerprint"]) == "" || !validComparison(r, s, key, str(v["fingerprint"]), v) {
			continue
		}
		if snapshot != "" && snapshot != str(v["fingerprint"]) {
			m["first_pass"] = false
		}
		snapshot = str(v["fingerprint"])
		passed++
	}
	if total > 0 && passed == total && m["first_pass"] == nil {
		m["first_pass"] = true
	}
	if s["state"] == "completed" && len(object(r["proofs"])) > 0 {
		m["task_checks_passed"] = true
		for key := range object(r["proofs"]) {
			if !currentPass(r, s, key, str(s["verified_snapshot"])) || s["verified_snapshot"] == nil {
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
func (f fraction) report() obj {
	out := obj{"count": f.yes, "observed": f.n, "rate": nil}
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

func (t *taskTotals) add(m obj) {
	t.total++
	if m["outcome_source"] == "audit" {
		t.audited++
	}
	t.reused += int(number(m["worker_reuses"], 0))
	t.worker.yes += int(number(m["worker_recoveries"], 0))
	t.worker.n += int(number(m["worker_recoveries"], 0) + number(m["worker_recovery_failures"], 0))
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
	if n := number(m["interventions"], -1); n >= 0 {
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
func (t taskTotals) report() obj {
	var unit any
	if t.successes > 0 && t.priced == t.closed {
		unit = t.cost / float64(t.successes)
	}
	return obj{"worker_recovery": t.worker.report(), "worker_reuses": t.reused, "audited": t.audited, "started": t.total, "closed": t.closed, "completed": t.completed, "task_checks_passed": t.proofs,
		"correct": t.correct.report(), "unattended_correct": t.unattended.report(), "false_completion": t.falseDone.report(),
		"first_pass": t.first.report(), "check_recovery": t.recovery.report(), "priced_and_graded": t.priced, "usd_per_success": unit}
}
