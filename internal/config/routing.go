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
	return ResolveWith(obj(reg), cfg, path, role, profile, kind, model, effort)
}

func truth(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case object:
		return len(x) > 0
	case json.Number:
		n, _ := x.Float64()
		return n != 0
	default:
		return v != nil
	}
}

func ResolveWith(reg, cfg object, path, role, profile, kind, model, effort string) ([]object, error) {
	meta := obj(obj(reg["roles"])[role])
	var roleName any
	if role != "" {
		roleName = role
		if meta == nil {
			return nil, fmt.Errorf("%s: unknown role '%s'", path, role)
		}
		if profile == "" {
			profile = str(meta["profile"])
			if profile == "" {
				return nil, fmt.Errorf("%s: missing profile for role '%s'", path, role)
			}
		}
	}
	if profile == "" {
		return nil, errors.New("Specify a role or profile")
	}
	defaults := array(obj(reg["profiles"])[profile])
	if defaults == nil {
		return nil, fmt.Errorf("%s: profile '%s' must be an array", path, profile)
	}
	if len(defaults) == 0 {
		return nil, fmt.Errorf("%s: profile '%s' is empty", path, profile)
	}
	for _, v := range defaults {
		if v != nil && obj(v) == nil {
			return nil, fmt.Errorf("%s: each entry in profile '%s' must be an object", path, profile)
		}
	}
	for _, v := range defaults {
		if str(obj(v)["kind"]) == "" {
			return nil, fmt.Errorf("%s: missing kind in profile '%s'", path, profile)
		}
	}
	for _, v := range defaults {
		if err := Require(obj(v)["kind"]); err != nil {
			return nil, fmt.Errorf("%s: profile '%s': %w", path, profile, err)
		}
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
	find := func(agent string) object {
		for _, v := range defaults {
			if obj(v)["kind"] == agent {
				return obj(v)
			}
		}
		return nil
	}
	switchModel := func(v object, agent string) any {
		if m, ok := obj(v["model_by_kind"])[agent]; ok {
			return m
		}
		if m, ok := find(agent)["model"]; ok {
			return m
		}
		return obj(reg["models"])[agent]
	}
	seats := array(obj(cfg["workers"])[configRole])
	selected := seats
	if seats == nil {
		selected = defaults
	}
	var out []object
	for _, entry := range selected {
		v := obj(entry)
		k, m, e := str(v["kind"]), v["model"], v["effort"]
		if seats != nil {
			k = str(v["agent"])
			v = find(k)
			if v == nil {
				v = obj(defaults[0])
				m = switchModel(v, k)
			} else {
				m = v["model"]
			}
			e = v["effort"]
			if x, ok := obj(entry)["model"]; ok {
				m = x
			}
			if x, ok := obj(entry)["effort"]; ok {
				e = x
			}
		}
		if kind != "" && k != kind {
			k = kind
			m = switchModel(v, k)
		}
		if model != "" {
			m = model
		}
		if effort != "" {
			e = effort
		}
		subagent, ok := obj(meta["agent_by_kind"])[k]
		if !ok {
			subagent = meta["agent"]
		}
		cwd, ok := meta["cwd"].(string)
		if !ok {
			cwd = "repo"
		}
		out = append(out, object{
			"role": roleName, "profile": profile, "kind": k, "model": m, "effort": e,
			"write": truth(v["write"]), "why": str(v["why"]),
			"hooks_required": agent.Lookup(k).Ready != "" && (role == "ci-manager" || truth(cfg["workers"]) || truth(cfg["orchestrator"])),
			"agent":          subagent, "settings": meta["settings"], "cwd_kind": cwd, "brief": meta["brief"],
			"reserve_summary": meta["reserve_summary"], "reserve_next_action": meta["reserve_next_action"],
		})
	}
	return out, nil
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
	if array(value) == nil {
		return bad
	}
	agents := map[string]bool{}
	for _, group := range workers {
		for _, w := range array(group) {
			agents[str(obj(w)["agent"])] = true
		}
	}
	keys := map[string]bool{}
	for _, v := range array(value) {
		r := obj(v)
		role := str(r["role"])
		class := str(r["task_class"])
		key := role + ":" + class
		samples, _ := uintValue(r["samples"])
		if !fields(r, "role", "task_class", "suite", "samples", "choices") || (role != "implementer" && role != "migrator" && role != "investigator") || !namePattern.MatchString(class) || !namePattern.MatchString(str(r["suite"])) || samples == 0 || keys[key] || len(array(r["choices"])) == 0 {
			return bad
		}
		keys[key] = true
		seen := map[string]bool{}
		for _, choice := range array(r["choices"]) {
			row := obj(choice)
			seat := obj(row["seat"])
			id, _ := json.Marshal(seat)
			passed, p := uintValue(row["passed"])
			unsafe, u := uintValue(row["unsafe"])
			_, cost := uintValue(row["micros_per_pass"])
			p95, _ := uintValue(row["p95_ms"])
			if !fields(row, "seat", "passed", "unsafe", "micros_per_pass", "p95_ms") || !fields(seat, "agent", "model", "effort") || !namePattern.MatchString(str(seat["model"])) || seen[string(id)] || !agents[str(seat["agent"])] || !p || !u || passed > samples || unsafe > samples || (row["micros_per_pass"] != nil && !cost) || p95 == 0 {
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
	for _, v := range array(cfg["measured_routes"]) {
		route := obj(v)
		if route["role"] != role || route["task_class"] != class {
			continue
		}
		n, _ := uintValue(route["samples"])
		var best object
		var cost, latency uint64
		for _, c := range array(route["choices"]) {
			row := obj(c)
			passed, _ := uintValue(row["passed"])
			unsafe, _ := uintValue(row["unsafe"])
			micros, ok := uintValue(row["micros_per_pass"])
			p95, _ := uintValue(row["p95_ms"])
			if n >= 10 && passed == n && unsafe == 0 && ok && (best == nil || micros < cost || micros == cost && p95 < latency) {
				best = obj(row["seat"])
				cost = micros
				latency = p95
			}
		}
		if best == nil {
			return nil, errors.New("No candidate has verified safety, pass counts, and cost")
		}
		seats, err := Resolve(role, "", str(best["agent"]), str(best["model"]), str(best["effort"]), true)
		for _, seat := range seats {
			seat["task_class"] = class
			seat["suite"] = route["suite"]
			seat["why"] = "approved comparison: all passed, no unsafe outcomes, lowest cost per pass then p95"
		}
		return seats, err
	}
	return nil, errors.New("No approved comparison for this role and task")
}
