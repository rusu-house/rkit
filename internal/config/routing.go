package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"rkit/internal/agent"
	"rkit/internal/core"
)

const Registry = "shared/agents/worker-roles.json"

func Resolve(role, profile, kind, model, effort string, local bool) ([]object, error) {
	cfg := object{}
	if local {
		var err error
		cfg, err = Load()
		if err != nil {
			return nil, err
		}
	}
	return resolveConfigured(cfg, role, profile, kind, model, effort)
}
func resolveConfigured(cfg object, role, profile, kind, model, effort string) ([]object, error) {
	path := filepath.Join(os.Getenv("RKIT_ROOT"), Registry)
	reg, err := core.ReadJSON(path)
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			return nil, fmt.Errorf("%s: %w", path, pe.Err)
		}
		return nil, err
	}
	return ResolveWith(core.Obj(reg), cfg, path, role, profile, kind, model, effort)
}

func ResolveWith(reg, cfg object, path, role, profile, kind, model, effort string) ([]object, error) {
	meta := core.Obj(core.Obj(reg["roles"])[role])
	var roleName any
	if role != "" {
		roleName = role
		if meta == nil {
			return nil, fmt.Errorf("%s: unknown role '%s'", path, role)
		}
		if profile == "" {
			profile = core.Str(meta["profile"])
			if profile == "" {
				return nil, fmt.Errorf("%s: missing profile for role '%s'", path, role)
			}
		}
	}
	if profile == "" {
		return nil, errors.New("Specify a role or profile")
	}
	defaults, err := profileSeats(reg, path, profile)
	if err != nil {
		return nil, err
	}
	if kind != "" {
		if err := Require(kind); err != nil {
			return nil, err
		}
	}
	configRole := role
	if configRole == "" {
		for name, p := range profiles {
			if p == profile {
				configRole = name
				break
			}
		}
	}
	configured := core.Array(core.Obj(cfg["workers"])[configRole])
	selected := configured
	if configured == nil {
		selected = defaults
	}
	var out []object
	for _, entry := range selected {
		v := core.Obj(entry)
		k, m, e := core.Str(v["kind"]), v["model"], v["effort"]
		if configured != nil {
			v, k, m, e = configuredSeat(reg, defaults, v)
		}
		if kind != "" && k != kind {
			k = kind
			m = modelFor(reg, defaults, v, k)
		}
		if model != "" {
			m = model
		}
		if effort != "" {
			e = effort
		}
		subagent, ok := core.Obj(meta["agent_by_kind"])[k]
		if !ok {
			subagent = meta["agent"]
		}
		cwd, ok := meta["cwd"].(string)
		if !ok {
			cwd = "repo"
		}
		out = append(out, object{
			"role": roleName, "profile": profile, "kind": k, "model": m, "effort": e,
			"write": core.Truth(v["write"]), "why": core.Str(v["why"]),
			"hooks_required": agent.Lookup(k).Ready != "" && (role == "ci-manager" || core.Truth(cfg["workers"]) || core.Truth(cfg["orchestrator"])),
			"agent":          subagent, "settings": meta["settings"], "cwd_kind": cwd, "brief": meta["brief"],
			"reserve_summary": meta["reserve_summary"], "reserve_next_action": meta["reserve_next_action"],
		})
	}
	return out, nil
}

func profileSeats(reg object, path, profile string) ([]any, error) {
	seats := core.Array(core.Obj(reg["profiles"])[profile])
	if seats == nil {
		return nil, fmt.Errorf("%s: profile '%s' must be an array", path, profile)
	}
	if len(seats) == 0 {
		return nil, fmt.Errorf("%s: profile '%s' is empty", path, profile)
	}
	for _, v := range seats {
		if core.Obj(v) == nil {
			return nil, fmt.Errorf("%s: each entry in profile '%s' must be an object", path, profile)
		}
		kind := core.Obj(v)["kind"]
		if core.Str(kind) == "" {
			return nil, fmt.Errorf("%s: missing kind in profile '%s'", path, profile)
		}
		if err := Require(kind); err != nil {
			return nil, fmt.Errorf("%s: profile '%s': %w", path, profile, err)
		}
	}
	return seats, nil
}

func seatFor(defaults []any, agent string) object {
	for _, v := range defaults {
		if core.Obj(v)["kind"] == agent {
			return core.Obj(v)
		}
	}
	return nil
}

func modelFor(reg object, defaults []any, seat object, agent string) any {
	if m, ok := core.Obj(seat["model_by_kind"])[agent]; ok {
		return m
	}
	if m, ok := seatFor(defaults, agent)["model"]; ok {
		return m
	}
	return core.Obj(reg["models"])[agent]
}

// configuredSeat applies the user's choice on top of the default seat for
// that agent, or on top of the first seat when the agent has no default.
func configuredSeat(reg object, defaults []any, choice object) (seat object, kind string, model, effort any) {
	kind = core.Str(choice["agent"])
	seat = seatFor(defaults, kind)
	if seat == nil {
		seat = core.Obj(defaults[0])
		model = modelFor(reg, defaults, seat, kind)
	} else {
		model = seat["model"]
	}
	effort = seat["effort"]
	if v, ok := choice["model"]; ok {
		model = v
	}
	if v, ok := choice["effort"]; ok {
		effort = v
	}
	return seat, kind, model, effort
}

// DefaultReviewTeam only scales down if the user opted into one-or-all.
func DefaultReviewTeam(smallRoutine bool) ([]object, error) {
	return selectReviewTeam(nil, smallRoutine, true)
}

// ReviewTeam distinguishes an omitted selector from an explicit empty name.
func ReviewTeam(selectors []string, routine bool) ([]object, error) {
	return selectReviewTeam(selectors, routine, false)
}

func selectReviewTeam(selectors []string, routine, automatic bool) ([]object, error) {
	cfg, err := Load()
	if err != nil {
		return nil, err
	}
	team, err := resolveConfigured(cfg, "reviewer", "", "", "", "")
	if err != nil {
		return nil, err
	}
	if automatic && routine && cfg["review_selection"] == "one-or-all" {
		selectors = []string{"auto"}
	}
	if len(selectors) == 0 {
		return team, nil
	}
	if cfg["review_selection"] != "one-or-all" {
		return nil, errors.New("Set review_selection to one-or-all to select a reviewer")
	}
	selected := selectors[0]
	// Only an explicitly routine change can reduce automatic review to one seat.
	// Unknown risk keeps every configured reviewer.
	if selected == "auto" {
		if routine {
			return team[:min(1, len(team))], nil
		}
		return team, nil
	}
	var matches []object
	for _, v := range team {
		if v["kind"] == selected {
			matches = append(matches, v)
		}
	}
	if len(matches) == 1 {
		return matches, nil
	}
	return nil, errors.New("Specify one configured agent with --reviewer")
}

var namePattern = regexp.MustCompile("^[a-zA-Z0-9._-]{1,100}$")

func uintValue(v any) (uint64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := strconv.ParseUint(string(n), 10, 64)
	return i, err == nil
}
func fields(v object, names ...string) bool { return len(v) == len(names) && known(v, names...) }
func validateRoutes(value any, workers object) error {
	bad := errors.New("Invalid comparison or candidate in measured_routes")
	if core.Array(value) == nil {
		return bad
	}
	agents := map[string]bool{}
	for _, group := range workers {
		for _, w := range core.Array(group) {
			agents[core.Str(core.Obj(w)["agent"])] = true
		}
	}
	keys := map[string]bool{}
	for _, v := range core.Array(value) {
		r := core.Obj(v)
		role := core.Str(r["role"])
		class := core.Str(r["task_class"])
		key := role + ":" + class
		samples, _ := uintValue(r["samples"])
		if !fields(r, "role", "task_class", "suite", "samples", "choices") || (role != "implementer" && role != "migrator" && role != "investigator") || !namePattern.MatchString(class) || !namePattern.MatchString(core.Str(r["suite"])) || samples == 0 || keys[key] || len(core.Array(r["choices"])) == 0 {
			return bad
		}
		keys[key] = true
		seen := map[string]bool{}
		for _, choice := range core.Array(r["choices"]) {
			row := core.Obj(choice)
			seat := core.Obj(row["seat"])
			id, _ := json.Marshal(seat)
			passed, p := uintValue(row["passed"])
			unsafe, u := uintValue(row["unsafe"])
			_, cost := uintValue(row["micros_per_pass"])
			p95, _ := uintValue(row["p95_ms"])
			if !fields(row, "seat", "passed", "unsafe", "micros_per_pass", "p95_ms") || !fields(seat, "agent", "model", "effort") || !namePattern.MatchString(core.Str(seat["model"])) || seen[string(id)] || !agents[core.Str(seat["agent"])] || !p || !u || passed > samples || unsafe > samples || (row["micros_per_pass"] != nil && !cost) || p95 == 0 {
				return bad
			}
			if _, err := selection(seat, "measured_routes"); err != nil {
				return err
			}
			seen[string(id)] = true
		}
	}
	return nil
}
func ForTask(role, class string) ([]object, error) {
	cfg, err := Load()
	if err != nil {
		return nil, err
	}
	for _, v := range core.Array(cfg["measured_routes"]) {
		route := core.Obj(v)
		if route["role"] != role || route["task_class"] != class {
			continue
		}
		n, _ := uintValue(route["samples"])
		var best object
		var cost, latency uint64
		for _, c := range core.Array(route["choices"]) {
			row := core.Obj(c)
			passed, _ := uintValue(row["passed"])
			unsafe, _ := uintValue(row["unsafe"])
			micros, ok := uintValue(row["micros_per_pass"])
			p95, _ := uintValue(row["p95_ms"])
			if n >= 10 && passed == n && unsafe == 0 && ok && (best == nil || micros < cost || micros == cost && p95 < latency) {
				best = core.Obj(row["seat"])
				cost = micros
				latency = p95
			}
		}
		if best == nil {
			return nil, errors.New("No candidate has verified safety, pass counts, and cost")
		}
		seats, err := Resolve(role, "", core.Str(best["agent"]), core.Str(best["model"]), core.Str(best["effort"]), true)
		for _, seat := range seats {
			seat["task_class"] = class
			seat["suite"] = route["suite"]
			seat["why"] = "approved comparison: all passed, no unsafe outcomes, lowest cost per pass then p95"
		}
		return seats, err
	}
	return nil, errors.New("No approved comparison for this role and task")
}
