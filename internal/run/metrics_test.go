package run

import "testing"

func TestMeasuredTotals(t *testing.T) {
	var a taskTotals
	a.add(obj{"state": "completed", "interventions": 0, "outcome": "correct", "cost_usd": 2})
	a.add(obj{"state": "completed", "interventions": 1, "outcome": "incorrect", "cost_usd": 1})
	a.add(obj{"state": "failed", "cost_usd": 1})
	if a.report()["usd_per_success"] != 4.0 || a.unattended.n != 2 || a.unattended.yes != 1 || a.falseDone.n != 2 || a.falseDone.yes != 1 {
		t.Fatal(a)
	}
	a.add(obj{"state": "completed", "interventions": 0})
	if a.report()["usd_per_success"] != nil || a.correct.n != 3 || a.unattended.n != 2 {
		t.Fatal(a)
	}
	if measuredTask(obj{"kind": "task", "trigger": obj{"type": "delivery.checks"}}, nil) {
		t.Fatal("double counted verification")
	}
}
func TestNativeTotals(t *testing.T) {
	a := obj{"type": "native.usage", "tokens": 11, "cost_usd": 0.5}
	b := obj{"type": "native.usage", "tokens": 3}
	m := measure(nil, nil, []obj{a, b})
	if m["native_tokens"] != int64(14) || m["native_cost_usd"] != nil || m["tokens"] != nil {
		t.Fatal(m)
	}
}

func TestMixedChecks(t *testing.T) {
	r := obj{"kind": "task", "objective": "Verify 0123456789012345678901234567890123456789", "trigger": obj{"type": "task"}, "original": "before", "checks": []any{"test"}, "proofs": obj{"test": "regression"}}
	last := obj{"state": "passed", "fingerprint": "after", "attempt": 0, "exit_code": 0}
	s := obj{"state": "completed", "verification": obj{"test": last}}
	r["trigger"] = "manual"
	if !measuredTask(r, s) || currentPass(r, s, "test", "after") {
		t.Fatal("legacy ordinary success reused")
	}
	if _, missing := checkReport(r, s, "after"); len(missing) != 1 {
		t.Fatal(missing)
	}
	s["baselines"] = obj{"test": obj{"fingerprint": "before", "exit_code": 1}}
	if currentPass(r, s, "test", "after") {
		t.Fatal("legacy success despite baseline")
	}
	last["original"] = "before"
	last["proof"] = "regression"
	if !currentPass(r, s, "test", "after") {
		t.Fatal("expected valid comparison")
	}
	log := []obj{{"type": "session.check", "command": "advisory", "result": obj{"state": "failed"}}, {"type": "session.check", "command": "test", "result": last}}
	if measure(r, s, log)["recovered"] != nil {
		t.Fatal("unrelated failure counted as recovery")
	}
	log = append(log, obj{"type": "session.check", "command": "advisory", "result": obj{"state": "failed", "retry": true}}, obj{"type": "session.check", "command": "advisory", "result": obj{"state": "passed"}})
	if measure(r, s, log)["recovered"] != true {
		t.Fatal("later success ignored")
	}
}

func TestLegacyEvidence(t *testing.T) {
	const head = "0123456789012345678901234567890123456789"
	r := obj{"kind": "task", "objective": "Verify " + head, "trigger": obj{}}
	s := obj{"state": "completed"}
	if !measuredTask(r, s) {
		t.Fatal("excluded by title")
	}
	s["summary"] = "Delivery checks passed for " + head
	if !measuredTask(r, s) {
		t.Fatal("excluded legacy user task without checks")
	}
	r["checks"] = []any{"true"}
	if !measuredTask(r, s) {
		t.Fatal("excluded unexecuted check")
	}
	s["verification"] = obj{"true": obj{"state": "passed"}}
	if measuredTask(r, s) {
		t.Fatal("included legacy delivery")
	}
	r["trigger"] = "manual"
	if !measuredTask(r, s) {
		t.Fatal("excluded explicitly triggered legacy task")
	}
	r["trigger"] = obj{}
	r["delivery_tag_supported"] = true
	if !measuredTask(r, s) {
		t.Fatal("excluded new task")
	}
	t.Setenv("PATH", t.TempDir())
	for _, group := range []string{"verification", "baselines"} {
		s[group] = obj{"check-fix": obj{"exit_code": 0}}
		for _, path := range []string{"/bin/check-fix", "./link"} {
			if !sameProbe(r, s, "check-fix", []string{path}, "other") {
				t.Fatal(group, path)
			}
		}
		if sameProbe(r, s, "check-fix", []string{"oracle", "other"}, "other") {
			t.Fatal("different args")
		}
		s[group] = obj{"check-fix": obj{"launched": false, "program": "", "state": "failed", "exit_code": -1}}
		if sameProbe(r, s, "check-fix", []string{"./independent-test"}, "other") {
			t.Fatal("unavailable check")
		}
		delete(s, group)
	}
}

func TestAuditAfterRetries(t *testing.T) {
	s := obj{"verification": obj{"probe": obj{"launched": false}}}
	rememberProbe(s, "probe", obj{"program": "first"})
	rememberProbe(s, "probe", obj{"program": "second"})
	rememberProbe(s, "probe", obj{"launched": false})
	t.Setenv("PATH", t.TempDir())
	for _, id := range []string{"first", "second", "third"} {
		if sameProbe(obj{}, s, "probe", []string{"./oracle"}, id) != (id != "third") {
			t.Fatal(id)
		}
	}
	rememberProbe(s, "probe", obj{"exit_code": 0})
	if !sameProbe(obj{}, s, "probe", []string{"./oracle"}, "third") {
		t.Fatal("unknown legacy program")
	}
}
