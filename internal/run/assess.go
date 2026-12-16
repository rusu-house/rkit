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
	rows, ok := batches.([]any)
	if !ok {
		return nil, 1, errors.New("Evidence must be an array")
	}
	e := evidence{plan: p, observed: map[string]object{}, times: map[string]time.Time{}, replaced: map[string]bool{}}
	e.subject, _ = subject(p["subject"])
	for _, batch := range rows {
		if err := e.add(core.Obj(batch)); err != nil {
			return nil, 1, err
		}
	}
	if err := e.replace(); err != nil {
		return nil, 1, err
	}
	overall := 0
	results := []object{}
	for _, goal := range core.Array(p["goals"]) {
		result, verdict := e.judge(core.Str(goal))
		results = append(results, result)
		overall = max(overall, verdict)
	}
	return object{"subject": e.subject, "environment": p["environment"], "build": p["build"], "verdict": verdicts[overall], "results": results, "ignored": e.ignored}, []int{0, 10, 11, 12}[overall], nil
}

type evidence struct {
	plan     object
	subject  object
	observed map[string]object
	times    map[string]time.Time
	replaced map[string]bool
	ignored  int
}

func (e *evidence) add(batch object) error {
	if err := fields(batch, "subject observations", "environment build"); err != nil {
		return err
	}
	from, err := subject(batch["subject"])
	if err != nil {
		return err
	}
	if !validScope(batch) {
		return errors.New("Invalid evidence target or build")
	}
	rows, ok := batch["observations"].([]any)
	if !ok {
		return errors.New("observations must be an array")
	}
	for _, row := range rows {
		obs := maps.Clone(core.Obj(row))
		if err := fields(obs, "id check source at verdict", "replaces"); err != nil {
			return err
		}
		if obs["replaces"] == nil {
			delete(obs, "replaces")
		}
		check, id := core.Str(obs["check"]), core.Str(obs["id"])
		if sources[check] == "" || !slices.Contains(verdicts, core.Str(obs["verdict"])) {
			return errors.New("Invalid evidence check or verdict")
		}
		if !reflect.DeepEqual(from, e.subject) || slices.Contains(goals["effect"], check) && !e.sameTarget(batch) {
			e.ignored++
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, core.Str(obs["at"]))
		if !tokenPattern.MatchString(id) || obs["source"] != sources[check] || err != nil {
			return errors.New("Invalid evidence ID, source, or timestamp")
		}
		if old := e.observed[id]; old != nil && !reflect.DeepEqual(old, obs) {
			return errors.New("Conflicting records for the same evidence ID")
		}
		e.observed[id], e.times[id] = obs, at
	}
	return nil
}

func (e *evidence) sameTarget(batch object) bool {
	return e.plan["environment"] != nil && e.plan["build"] != nil && batch["environment"] == e.plan["environment"] && batch["build"] == e.plan["build"]
}

func (e *evidence) replace() error {
	for _, id := range core.SortedKeys(e.observed) {
		obs := e.observed[id]
		if obs["replaces"] == nil {
			continue
		}
		old := core.Str(obs["replaces"])
		prev := e.observed[old]
		if prev == nil {
			return errors.New("No matching evidence to replace")
		}
		if prev["check"] != obs["check"] || !e.times[old].Before(e.times[id]) || e.replaced[old] || obs["verdict"] == "unknown" || obs["verdict"] == "pending" {
			return errors.New("Provide one conclusive rerun of the same check")
		}
		e.replaced[old] = true
	}
	return nil
}

func (e *evidence) judge(goal string) (object, int) {
	verdict := 0
	missing, used, counter := []string{}, []string{}, []string{}
	for _, check := range goals[goal] {
		best := -1
		for _, id := range core.SortedKeys(e.observed) {
			obs := e.observed[id]
			if obs["check"] != check || e.replaced[id] {
				continue
			}
			used = append(used, id)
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
	if goal == "effect" && (e.plan["build"] == nil || e.plan["environment"] == nil) {
		verdict = max(verdict, 2)
	}
	owner := "coordinator"
	if verdict == 3 {
		owner = "implementer"
	}
	return object{"goal": goal, "verdict": verdicts[verdict], "evidence": used, "missing": missing, "counterexamples": counter, "owner": owner, "next": nextSteps[verdict]}, verdict
}

func assess(o options) (any, int, error) {
	var incoming any = []any{}
	var err error
	if o.has("--evidence") {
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
	batches, err := savedEvidence(dir, r, p)
	if err != nil {
		return nil, 1, err
	}
	if o.has("--evidence") {
		if o.number("--expected-revision", -1) != rev(s) {
			return nil, 1, errors.New("Specify the latest session revision")
		}
		if batches, err = addEvidence(batches, incoming, p); err != nil {
			return nil, 1, err
		}
	}
	result, code, err := evaluate(p, batches)
	if err != nil {
		return nil, 1, err
	}
	result["revision"] = rev(s)
	if o.has("--evidence") {
		if result["ignored"] != 0 {
			return nil, 1, errors.New("Evidence is for a different target or build")
		}
		err = core.AtomicJSON(filepath.Join(dir, "assessment.json"), object{"run_id": r["run_id"], "plan": p, "batches": batches, "result": result})
	}
	return result, code, err
}

func savedEvidence(dir string, r, plan object) ([]any, error) {
	path := filepath.Join(dir, "assessment.json")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return []any{}, nil
	}
	saved, err := core.ReadJSON(path)
	if err != nil {
		return nil, err
	}
	prior := core.Obj(saved)
	if !reflect.DeepEqual(prior["plan"], plan) || !reflect.DeepEqual(prior["run_id"], r["run_id"]) {
		return nil, errors.New("Saved assessment refers to another subject")
	}
	batches, ok := prior["batches"].([]any)
	if !ok {
		return nil, errors.New("Cannot verify saved evidence")
	}
	return batches, nil
}

func addEvidence(batches []any, incoming any, plan object) ([]any, error) {
	rows, ok := incoming.([]any)
	if !ok {
		return nil, errors.New("Evidence must be an array")
	}
	for _, row := range rows {
		if !reflect.DeepEqual(core.Obj(row)["subject"], plan["subject"]) {
			return nil, errors.New("Evidence is for a different revision")
		}
		if !slices.ContainsFunc(batches, func(old any) bool { return reflect.DeepEqual(old, row) }) {
			batches = append(batches, row)
		}
	}
	return batches, nil
}

// Assessment is read-only and used by resume after the caller checked ownership.
func Assessment(dir string) (object, error) {
	r, err := Spec(dir)
	if err != nil {
		return nil, err
	}
	plan := core.Obj(core.Obj(r["trigger"])["assessment"])
	batches, err := savedEvidence(dir, r, plan)
	if err != nil {
		return nil, err
	}
	report, _, err := evaluate(plan, batches)
	return report, err
}
