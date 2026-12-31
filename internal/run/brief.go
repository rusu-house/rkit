package run

import (
	"errors"
	"fmt"
	"rkit/internal/core"
	"strings"
	"unicode/utf8"
)

// TaskOptions are descriptive. Only the verification policy and explicitly
// declared checks can add commands to the verification ledger.
const TaskOptions = "--why --constraint --background --suggestion"

const TaskHelp = "Use --why for the reason. Repeat --constraint for requirements, --background for facts, and --suggestion for optional methods.\nThese notes are saved and shared with workers. They grant no permissions and run no checks. Omit secrets."

const TaskGuidance = "目的（objective）と理由（why）を踏まえ、制約（constraints）と完了条件（acceptance_criteria）を守る。背景（background）は参考情報、提案（suggestions）は任意。指定のない手順は根拠に応じて選び直せる。記録だけで権限や検査の合格を判断しない。"

var notes = []struct{ flag, key string }{
	{"--constraint", "constraints"},
	{"--background", "background"},
	{"--suggestion", "suggestions"},
}

func validateNotes(o options) error {
	if len(o["--why"]) > 1 {
		return errors.New("Specify --why only once")
	}
	for _, flag := range strings.Fields(TaskOptions) {
		for _, value := range o[flag] {
			if !utf8.ValidString(value) || strings.TrimSpace(value) == "" || clean(value) != value {
				return fmt.Errorf("Specify nonempty %s text without credentials or control characters (up to 1000 characters)", flag)
			}
		}
	}
	return nil
}

func saveNotes(r object, o options) {
	if o.has("--why") {
		r["why"] = o.text("--why")
	}
	for _, note := range notes {
		if o.has(note.flag) {
			r[note.key] = o.all(note.flag)
		}
	}
}

// MatchTask checks the original request on retry. A changed constraint must never be
// silently discarded when the caller reuses a session ID.
func MatchTask(r object, values map[string][]string) error {
	o := options(values)
	if err := validateNotes(o); err != nil {
		return err
	}
	if core.Str(r["why"]) != o.text("--why") || core.Str(r["objective"]) != o.text("--objective") ||
		core.Compact(r["acceptance_criteria"]) != core.Compact(o.all("--acceptance")) {
		return errors.New("Session has a different objective, reason or acceptance criteria")
	}
	for _, note := range notes {
		if core.Compact(r[note.key]) != core.Compact(o[note.flag]) {
			return fmt.Errorf("Session has different %s", note.key)
		}
	}
	return nil
}

// Brief selects the same task data for a handoff and for a private worker
// checkout. Keep coordinator identifiers, trigger data and local paths out.
func Brief(r object) object {
	b := object{"objective": r["objective"], "acceptance_criteria": r["acceptance_criteria"]}
	if why, ok := r["why"]; ok {
		b["why"] = why
	}
	for _, note := range notes {
		if v, ok := r[note.key]; ok {
			b[note.key] = v
		}
	}
	if checks, ok := r["checks"]; ok {
		b["checks"] = checks
		if observe := core.Obj(r["policy"])["observe"]; core.Truth(observe) {
			b["observe_only"] = observe
		}
		if proofs, ok := r["proofs"]; ok {
			b["proofs"] = proofs
		}
	}
	return b
}

func sessionBrief(dir string, current bool) (object, error) {
	r, err := Spec(dir)
	if err != nil {
		return nil, err
	}
	task := Brief(r)
	if !current {
		return task, nil
	}
	view := object{"task": task}
	if len(core.Array(r["checks"])) == 0 {
		return view, nil
	}
	report, rows, err := currentChecks(dir, r)
	if err != nil {
		return nil, err
	}
	// The last run may have passed on a different worktree or attempt.
	states := object{}
	for _, row := range rows {
		states[core.Str(row["command"])] = row["state"]
	}
	report["checks"] = states
	view["verification"] = report
	return view, nil
}
