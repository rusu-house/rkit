package review

import (
	"bytes"
	"rkit/internal/config"
	"strconv"
)

// Only small, explicitly routine changes qualify for the configured single seat.
// Missing statistics, binaries and unfamiliar output keep the whole team.
func smallDiff(stats []byte) bool {
	rows := bytes.Split(bytes.TrimSuffix(stats, []byte{0}), []byte{0})
	if len(rows) > 8 {
		return false
	}
	remaining := 200
	for _, row := range rows {
		fields := bytes.SplitN(row, []byte{'\t'}, 3)
		if len(fields) != 3 || len(fields[2]) == 0 {
			return false
		}
		for _, v := range fields[:2] {
			n, err := strconv.Atoi(string(v))
			if err != nil || n < 0 || n > remaining {
				return false
			}
			remaining -= n
		}
	}
	return true
}

func singleSeat(d diff, human object) bool {
	if human["required"] == false {
		stats, err := git(d.cwd, "diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", d.fork, d.head, "--")
		return err == nil && smallDiff(stats)
	}
	return false
}

func selectTeam(d diff, human object) ([]object, error) {
	return config.DefaultReviewTeam(singleSeat(d, human))
}

// Advice never relaxes project checks, review or publication permissions.
func recommendations(human object, single bool) object {
	risk, plan, models, team := "standard", "as_needed", "as_needed", "configured"
	if human["required"] == false && single {
		risk, plan, models = "minor", "skip", "configured"
		if seats, err := config.DefaultReviewTeam(true); err == nil && len(seats) == 1 {
			team, models = "single", "skip"
		}
	} else if human["required"] != false {
		risk, plan, models = "high", "recommended", "recommended_if_available"
	}
	return object{"risk": risk, "detailed_plan": plan, "multiple_models": models, "delivery_review": team, "parallel": "estimate_with_worker_plan"}
}
