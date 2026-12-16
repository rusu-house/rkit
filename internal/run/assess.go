package run

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"rkit/internal/core"
	"slices"
	"strings"
	"time"
)

var goals = map[string][]string{
	"local":  {"reproduction", "control", "local-checks"},
	"merge":  {"local-checks", "review", "requirements", "merged", "tree-match"},
	"effect": {"deployment", "comparison", "safety"},
}
var sources = map[string]string{"reproduction": "test", "control": "test", "local-checks": "test", "review": "review", "requirements": "forge", "merged": "forge", "tree-match": "git", "deployment": "deploy", "comparison": "measurement", "safety": "measurement"}
var verdicts = []string{"met", "pending", "unknown", "fix"}
var nextSteps = []string{"report-evidence", "collect-missing", "restore-source-or-authority", "reproduce-counterexample"}
var tokenPattern = regexp.MustCompile("^[A-Za-z0-9._:/@-]{1,200}$")
var oidPattern = regexp.MustCompile("^([a-f0-9]{40}|[a-f0-9]{64})$")

func fields(record object, required, optional string) error {
	allowed := strings.Fields(required + " " + optional)
	for _, k := range core.SortedKeys(record) {
		if !slices.Contains(allowed, k) {
			return fmt.Errorf("unknown field %q", k)
		}
	}
	for _, k := range strings.Fields(required) {
		if _, ok := record[k]; !ok {
			return fmt.Errorf("missing field %q", k)
		}
	}
	for _, k := range allowed {
		if k == "subject" || k == "goals" || k == "observations" {
			continue
		}
		if _, ok := record[k].(string); !ok && (record[k] != nil || !slices.Contains(strings.Fields(optional), k)) {
			return fmt.Errorf("expected string for %s", k)
		}
	}
	return nil
}
func subject(v any) (object, error) {
	s := maps.Clone(core.Obj(v))
	if err := fields(s, "repository head base policy", "worktree"); err != nil {
		return nil, err
	}
	if s["worktree"] == nil {
		delete(s, "worktree")
	}
	return s, nil
}
func validScope(p object) bool {
	for _, k := range []string{"environment", "build"} {
		if p[k] != nil && !tokenPattern.MatchString(core.Str(p[k])) {
			return false
		}
	}
	return true
}
func validatePlan(p object) error {
	if err := fields(p, "subject goals", "environment build"); err != nil {
		return err
	}
	sub, err := subject(p["subject"])
	if err != nil {
		return err
	}
	invalid := errors.New("Check subject version, policy, and goal. Worktree fingerprints require local scope.")
	seen := map[string]bool{}
	for _, g := range core.Array(p["goals"]) {
		if goals[core.Str(g)] == nil || seen[core.Str(g)] {
			return invalid
		}
		seen[core.Str(g)] = true
	}
	head, base, work := core.Str(sub["head"]), core.Str(sub["base"]), core.Str(sub["worktree"])
	if len(seen) == 0 || !tokenPattern.MatchString(core.Str(sub["repository"])) || !tokenPattern.MatchString(core.Str(sub["policy"])) || len(head) != len(base) || !oidPattern.MatchString(head) || !oidPattern.MatchString(base) {
		return invalid
	}
	if sub["worktree"] != nil && (len(work) != 64 || !oidPattern.MatchString(work) || len(seen) != 1 || !seen["local"]) {
		return invalid
	}
	if !validScope(p) {
		return errors.New("Invalid deployment target or build ID")
	}
	return nil
}

func evaluate(p object, batches any) (object, int, error) {
	if err := validatePlan(p); err != nil {
		return nil, 1, err
	}
	if _, ok := batches.([]any); !ok {
		return nil, 1, errors.New("Evidence must be an array")
	}
	selected, _ := subject(p["subject"])
	observed := map[string]object{}
	times := map[string]time.Time{}
	ignored := 0
	for _, v := range core.Array(batches) {
		b := core.Obj(v)
		if err := fields(b, "subject observations", "environment build"); err != nil {
			return nil, 1, err
		}
		sub, err := subject(b["subject"])
		if err != nil {
			return nil, 1, err
		}
		if !validScope(b) {
			return nil, 1, errors.New("Invalid evidence target or build")
		}
		rows, ok := b["observations"].([]any)
		if !ok {
			return nil, 1, errors.New("observations must be an array")
		}
		for _, row := range rows {
			obs := maps.Clone(core.Obj(row))
			if err := fields(obs, "id check source at verdict", "replaces"); err != nil {
				return nil, 1, err
			}
			if obs["replaces"] == nil {
				delete(obs, "replaces")
			}
			check, id := core.Str(obs["check"]), core.Str(obs["id"])
			if sources[check] == "" || !slices.Contains(verdicts, core.Str(obs["verdict"])) {
				return nil, 1, errors.New("Invalid evidence check or verdict")
			}
			deployed := slices.Contains(goals["effect"], check)
			if !reflect.DeepEqual(sub, selected) || (deployed && (p["environment"] == nil || p["build"] == nil || b["environment"] != p["environment"] || b["build"] != p["build"])) {
				ignored++
				continue
			}
			at, err := time.Parse(time.RFC3339Nano, core.Str(obs["at"]))
			if !tokenPattern.MatchString(id) || obs["source"] != sources[check] || err != nil {
				return nil, 1, errors.New("Invalid evidence ID, source, or timestamp")
			}
			if old := observed[id]; old != nil && !reflect.DeepEqual(old, obs) {
				return nil, 1, errors.New("Conflicting records for the same evidence ID")
			}
			observed[id], times[id] = obs, at
		}
	}
	replaced := map[string]bool{}
	ids := core.SortedKeys(observed)
	for _, id := range ids {
		obs := observed[id]
		if obs["replaces"] == nil {
			continue
		}
		old := core.Str(obs["replaces"])
		prev := observed[old]
		if prev == nil {
			return nil, 1, errors.New("No matching evidence to replace")
		}
		if prev["check"] != obs["check"] || !times[old].Before(times[id]) || replaced[old] || obs["verdict"] == "unknown" || obs["verdict"] == "pending" {
			return nil, 1, errors.New("Provide one conclusive rerun of the same check")
		}
		replaced[old] = true
	}
	overall := 0
	results := []object{}
	for _, goal := range core.Array(p["goals"]) {
		verdict := 0
		missing, evidence, counter := []string{}, []string{}, []string{}
		for _, check := range goals[core.Str(goal)] {
			best := -1
			for _, id := range ids {
				obs := observed[id]
				if obs["check"] != check || replaced[id] {
					continue
				}
				evidence = append(evidence, id)
				if obs["verdict"] == "fix" {
					counter = append(counter, id)
				}
				best = max(best, slices.Index(verdicts, core.Str(obs["verdict"])))
			}
			if best < 0 {
				best = 1
			}
			if best != 0 {
				missing = append(missing, check)
			}
			verdict = max(verdict, best)
		}
		if goal == "effect" && (p["build"] == nil || p["environment"] == nil) {
			verdict = max(verdict, 2)
		}
		owner := "coordinator"
		if verdict == 3 {
			owner = "implementer"
		}
		results = append(results, object{"goal": goal, "verdict": verdicts[verdict], "evidence": evidence, "missing": missing, "counterexamples": counter, "owner": owner, "next": nextSteps[verdict]})
		overall = max(overall, verdict)
	}
	return object{"subject": selected, "environment": p["environment"], "build": p["build"], "verdict": verdicts[overall], "results": results, "ignored": ignored}, []int{0, 10, 11, 12}[overall], nil
}

func assess(o options) (any, int, error) {
	var incoming any = []any{}
	var err error
	adding := o.has("--evidence")
	if adding {
		incoming, err = core.ReadJSON(o.text("--evidence"))
		if err != nil {
			return nil, 1, err
		}
	}
	if o.has("--plan") && !o.has("--run-dir") && !o.has("--expected-revision") {
		p, err := core.ReadJSON(o.text("--plan"))
		if err != nil {
			return nil, 1, err
		}
		return evaluate(core.Obj(p), incoming)
	}
	if o.has("--plan") || !o.has("--run-dir") {
		return nil, 1, errors.New("Specify either --plan or --run-dir")
	}
	dir := o.text("--run-dir")
	if !core.IsFile(filepath.Join(dir, "run.json")) {
		return nil, 1, errors.New("Session not found")
	}
	guard, err := lock(dir)
	if err != nil {
		return nil, 1, err
	}
	defer guard.Close()
	r, err := Spec(dir)
	if err != nil {
		return nil, 1, err
	}
	s, err := Status(dir)
	if err != nil {
		return nil, 1, err
	}
	owner := core.Str(core.Obj(r["coordinator"])["session_id"])
	if _, worker := os.LookupEnv("RKIT_RUN_DIR"); worker || owner == "" || owner != core.CallerSession() || !reflect.DeepEqual(r["run_id"], s["run_id"]) {
		return nil, 1, errors.New("Use the conversation that owns this work session")
	}
	p := core.Obj(core.Obj(r["trigger"])["assessment"])
	if err := validatePlan(p); err != nil {
		return nil, 1, err
	}
	path := filepath.Join(dir, "assessment.json")
	batches := []any{}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		prior, e := core.ReadJSON(path)
		if e != nil {
			return nil, 1, e
		}
		if !reflect.DeepEqual(core.Obj(prior)["plan"], p) || !reflect.DeepEqual(core.Obj(prior)["run_id"], r["run_id"]) {
			return nil, 1, errors.New("Saved assessment refers to another subject")
		}
		var ok bool
		batches, ok = core.Obj(prior)["batches"].([]any)
		if !ok {
			return nil, 1, errors.New("Cannot verify saved evidence")
		}
	}
	if adding {
		if o.number("--expected-revision", -1) != rev(s) {
			return nil, 1, errors.New("Specify the latest session revision")
		}
		rows, ok := incoming.([]any)
		if !ok {
			return nil, 1, errors.New("Evidence must be an array")
		}
		for _, row := range rows {
			if !reflect.DeepEqual(core.Obj(row)["subject"], p["subject"]) {
				return nil, 1, errors.New("Evidence is for a different revision")
			}
			if !slices.ContainsFunc(batches, func(old any) bool { return reflect.DeepEqual(old, row) }) {
				batches = append(batches, row)
			}
		}
	}
	result, code, err := evaluate(p, batches)
	if err != nil {
		return nil, 1, err
	}
	result["revision"] = rev(s)
	if adding {
		if result["ignored"] != 0 {
			return nil, 1, errors.New("Evidence is for a different target or build")
		}
		err = core.AtomicJSON(path, object{"run_id": r["run_id"], "plan": p, "batches": batches, "result": result})
	}
	return result, code, err
}

// Assessment is read-only and used by resume after the caller checked ownership.
func Assessment(dir string) (object, error) {
	r, err := Spec(dir)
	if err != nil {
		return nil, err
	}
	plan := core.Obj(core.Obj(r["trigger"])["assessment"])
	batches := []any{}
	path := filepath.Join(dir, "assessment.json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		prior, e := core.ReadJSON(path)
		if e != nil {
			return nil, e
		}
		if !reflect.DeepEqual(core.Obj(prior)["plan"], plan) || !reflect.DeepEqual(core.Obj(prior)["run_id"], r["run_id"]) {
			return nil, errors.New("Saved assessment refers to another subject")
		}
		var ok bool
		batches, ok = core.Obj(prior)["batches"].([]any)
		if !ok {
			return nil, errors.New("Cannot verify saved evidence")
		}
	}
	report, _, err := evaluate(plan, batches)
	return report, err
}
