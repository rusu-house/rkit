package run

import "testing"

func TestMeasuredTotals(t *testing.T) {
	var a taskTotals
	a.add(object{"state": "completed", "interventions": 0, "outcome": "correct", "cost_usd": 2})
	a.add(object{"state": "completed", "interventions": 1, "outcome": "incorrect", "cost_usd": 1})
	a.add(object{"state": "failed", "cost_usd": 1})
	if a.report()["usd_per_success"] != 4.0 || a.unattended.n != 2 || a.unattended.yes != 1 || a.falseDone.n != 2 || a.falseDone.yes != 1 {
		t.Fatal(a)
	}
	a.add(object{"state": "completed", "interventions": 0})
	if a.report()["usd_per_success"] != nil || a.correct.n != 3 || a.unattended.n != 2 {
		t.Fatal(a)
	}
	if measuredTask(object{"kind": "task", "trigger": object{"type": "delivery.checks"}}) {
		t.Fatal("double counted verification")
	}
}
func TestExecUsageTotals(t *testing.T) {
	a := object{"type": "native.usage", "tokens": 11, "cost_usd": 0.5}
	b := object{"type": "native.usage", "tokens": 3}
	m := measure(nil, nil, []object{a, b})
	if m["native_tokens"] != int64(14) || m["native_cost_usd"] != nil || m["tokens"] != nil {
		t.Fatal(m)
	}
}

func TestRegressionNeedsOriginalFailureAndCurrentPass(t *testing.T) {
	r := object{"kind": "task", "objective": "Verify 0123456789012345678901234567890123456789", "trigger": "manual", "original": "before", "checks": []any{"test"}, "proofs": object{"test": "regression"}}
	last := object{"state": "passed", "fingerprint": "after", "attempt": 0, "exit_code": 0}
	s := object{"state": "completed", "verified_snapshot": "after", "verification": object{"test": last}}
	if !measuredTask(r) {
		t.Fatal("manual task excluded by objective text")
	}
	check := func(step string, want bool) {
		t.Helper()
		_, missing := checkReport(r, s, "after")
		if (len(missing) == 0) != want || measure(r, s, nil)["task_checks_passed"] != want {
			t.Fatalf("%s: missing %v and metrics %v, want pass %t", step, missing, measure(r, s, nil), want)
		}
	}
	check("ordinary pass", false)
	s["baselines"] = object{"test": object{"fingerprint": "before", "exit_code": 1}}
	check("pass before comparison", false)
	last["original"] = "before"
	last["proof"] = "regression"
	check("valid comparison", true)
	last["exit_code"] = 1
	check("nonzero exit despite passed state", false)
	last["exit_code"] = 0
	s["attempt"] = 1
	check("previous attempt", false)
}

func TestRecoveryRequiresTheFailedCheckToPass(t *testing.T) {
	r := object{"kind": "task"}
	s := object{"state": "completed"}
	last := object{"state": "passed", "exit_code": 0}
	log := []object{{"type": "session.check", "command": "advisory", "result": object{"state": "failed"}}, {"type": "session.check", "command": "test", "result": last}}
	if measure(r, s, log)["recovered"] != nil {
		t.Fatal("unrelated failure counted as recovery")
	}
	log = append(log, object{"type": "session.check", "command": "advisory", "result": object{"state": "failed", "retry": true}}, object{"type": "session.check", "command": "advisory", "result": object{"state": "passed"}})
	if measure(r, s, log)["recovered"] != true {
		t.Fatal("later success ignored")
	}
}

func TestUnidentifiedProbe(t *testing.T) {
	r, s := object{}, object{}
	t.Setenv("PATH", t.TempDir())
	for _, group := range []string{"verification", "baselines"} {
		s[group] = object{"check-fix": object{"exit_code": 0}}
		for _, path := range []string{"/bin/check-fix", "./link"} {
			if !sameProbe(r, s, "check-fix", []string{path}, "other") {
				t.Fatal(group, path)
			}
		}
		if sameProbe(r, s, "check-fix", []string{"oracle", "other"}, "other") {
			t.Fatal("different args")
		}
		s[group] = object{"check-fix": object{"launched": false, "program": "", "state": "failed", "exit_code": -1}}
		if sameProbe(r, s, "check-fix", []string{"./independent-test"}, "other") {
			t.Fatal("unavailable check")
		}
		delete(s, group)
	}
}

func TestAuditAfterRetries(t *testing.T) {
	s := object{"verification": object{"probe": object{"launched": false}}}
	rememberProbe(s, "probe", object{"program": "first"})
	rememberProbe(s, "probe", object{"program": "second"})
	rememberProbe(s, "probe", object{"launched": false})
	t.Setenv("PATH", t.TempDir())
	for _, id := range []string{"first", "second", "third"} {
		if sameProbe(object{}, s, "probe", []string{"./oracle"}, id) != (id != "third") {
			t.Fatal(id)
		}
	}
	rememberProbe(s, "probe", object{"exit_code": 0})
	if !sameProbe(object{}, s, "probe", []string{"./oracle"}, "third") {
		t.Fatal("unknown program")
	}
}
