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
	if measuredTask(obj{"kind": "task", "trigger": obj{"type": "delivery.checks"}}) {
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
