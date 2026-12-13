package run

// Record what enforcement would have done at completion. Never infer it later
// from the current checkout. No command strings or subprocess output in stats.
func observation(r, s obj, snapshot string, snapshotErr error) obj {
	m := object(r["policy"])
	if m["mode"] != "observe" {
		return nil
	}
	result := obj{"policy_blob": m["blob"], "result": "pass", "checks": map[string]int{}}
	if snapshotErr != nil {
		result["result"] = "unknown"
		return result
	}
	result["fingerprint"] = snapshot
	if policyIssue(r) != nil {
		result["policy_changed"] = true
		result["result"] = "would_block"
	}
	rows, _ := checkReport(r, s, snapshot)
	counts := result["checks"].(map[string]int)
	for _, row := range rows {
		if !projectCommand(r, str(row["command"])) {
			continue
		}
		state := str(row["state"])
		switch state {
		case "pending", "failed", "running", "stale":
		case "passed":
			if number(object(row["last"])["exit_code"], -1) != 0 {
				state = "failed"
			}
		default:
			state = "unknown"
		}
		counts[state]++
		if state != "passed" {
			result["result"] = "would_block"
		}
	}
	return result
}

func (t *tally) observe(data obj) {
	result := str(data["result"])
	if result != "unknown" && result != "pass" && result != "would_block" {
		return
	}
	if t.observations == nil {
		t.observations = map[string]int64{}
	}
	t.observations["sessions"]++
	t.observations[result]++
	if data["policy_changed"] == true {
		t.observations["policy_changed"]++
	}
	for _, k := range []string{"pending", "failed", "running", "stale", "passed", "unknown"} {
		if n := number(object(data["checks"])[k], 0); n > 0 {
			t.observations["checks_"+k] += n
		}
	}
}
