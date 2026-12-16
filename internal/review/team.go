package review

import (
	"rkit/internal/config"
	"rkit/internal/core"
)

// ordinary changes need one reviewer. Protected paths and diffs that could not
// be inspected need all of them.
func ordinary(human object) bool {
	switch human["reason"] {
	case "routine", "unclassified", "deletion":
		return true
	}
	return false
}

// selectTeam puts the lead reviewer first, in the configured order.
func selectTeam(human object, all bool) ([]object, error) {
	team, err := config.Resolve("reviewer", "", "", "", "", true)
	if err != nil || all || !ordinary(human) {
		return team, err
	}
	return team[:min(1, len(team))], nil
}

// shortTeam reports whether the change came to need more reviewers than the
// review started with.
func shortTeam(cwd string, trigger object, head string) bool {
	slots, explicit := trigger["reviewer_slots"]
	if !explicit {
		return false
	}
	human, err := Assess(cwd, core.Str(trigger["base_sha"]), head)
	if err != nil {
		return true
	}
	team, err := selectTeam(human, false)
	return err != nil || len(core.Array(slots)) < len(team)
}

// Advice never relaxes project checks, review or publication permissions.
func recommendations(human object) object {
	risk, plan, models, team := "standard", "as_needed", "as_needed", "single"
	if !ordinary(human) {
		risk, plan, models, team = "high", "recommended", "recommended_if_available", "all"
	} else if human["reason"] == "routine" {
		risk, plan, models = "minor", "skip", "skip"
	}
	return object{"risk": risk, "detailed_plan": plan, "multiple_models": models, "delivery_review": team, "parallel": "estimate_with_worker_plan"}
}
