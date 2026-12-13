package pr

import "testing"

func TestShipReadiness(t *testing.T) {
	s := shipment{landing: landing{head: "abc", branch: "feat"}, base: "base"}
	data := func() object {
		return object{"state": "OPEN", "head": "abc", "head_name": "feat", "base_name": "main", "base": "base", "draft": false, "threads": []object{}, "can_probe": true}
	}
	pass := []object{{"bucket": "pass"}}
	for k, v := range (object{"state": "CLOSED", "head": "other", "head_name": "other", "base_name": "other", "base": "new", "draft": true, "threads": []object{{"is_resolved": false}}, "can_probe": false, "review_decision": "CHANGES_REQUESTED"}) {
		pr := data()
		pr[k] = v
		if ok, _ := s.ready(pr, pass, true); ok {
			t.Fatal(k)
		}
	}
	for _, bucket := range []string{"pending", "fail", "cancel", "skipping", ""} {
		if ok, _ := s.ready(data(), []object{{"bucket": bucket}}, true); ok {
			t.Fatal(bucket)
		}
	}
	if ok, _ := s.ready(data(), nil, false); ok {
		t.Fatal("no checks")
	}
	if ok, err := s.ready(data(), nil, true); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := s.ready(data(), pass, false); !ok || err != nil {
		t.Fatal(ok, err)
	}
	s.human = true
	if ok, _ := s.ready(data(), pass, false); ok {
		t.Fatal("no approval")
	}
}
