package review

import (
	"fmt"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/shell"
	"slices"
	"strings"
)

func (rv reviewer) last() round {
	if len(rv.Rounds) == 0 {
		return round{}
	}
	return rv.Rounds[len(rv.Rounds)-1]
}

func (l *ledger) confirmed(f *finding) bool {
	seen := f.Round
	if c := f.Closure; c != nil {
		if c.Status == closed {
			return true
		}
		seen = c.Round
	}
	for _, rv := range l.Reviewers {
		if rv.ID == f.Reviewer {
			last := rv.last()
			return last.Verdict == pass && last.Number > seen
		}
	}
	return false
}

type reason struct {
	Code      string   `json:"code"`
	Findings  []string `json:"findings,omitempty"`
	Reviewers []string `json:"reviewers,omitempty"`
}

func (l *ledger) blockers() []reason {
	missing := reason{Code: "no-verdict"}
	pending := reason{Code: "undecided"}
	unresolved := reason{Code: "open-must-fix"}
	unchecked := reason{Code: "unconfirmed-fix"}
	for _, rv := range l.Reviewers {
		switch rv.last().Verdict {
		case "":
			missing.Reviewers = append(missing.Reviewers, rv.ID)
		case undecided:
			pending.Reviewers = append(pending.Reviewers, rv.ID)
		}
	}
	for _, f := range l.Findings {
		if f.Severity != must {
			continue
		}
		if f.Disposition == nil {
			unresolved.Findings = append(unresolved.Findings, f.ID)
		} else if core.Obj(f.Disposition)["kind"] == "fixed" && !l.confirmed(f) {
			unchecked.Findings = append(unchecked.Findings, f.ID)
		}
	}
	return slices.DeleteFunc([]reason{missing, pending, unresolved, unchecked}, func(r reason) bool { return len(r.Findings)+len(r.Reviewers) == 0 })
}
func explain(dir string, reasons []reason) string {
	gate, path := shell.Quote(core.Executable())+" review", shell.Quote(dir)
	lines := []string{"Cannot finish review."}
	for _, r := range reasons {
		ids := strings.Join(append(r.Findings, r.Reviewers...), ", ")
		var msg string
		switch r.Code {
		case "open-must-fix":
			msg = fmt.Sprintf("- Open must-fix findings: %s. Run %s dispose %s <ID> --fixed <commit> or --deferred '<reason>'. Explain deferrals in the PR.", ids, gate, path)
		case "unconfirmed-fix":
			msg = fmt.Sprintf("- Unverified fixes: %s. Run %s rereview %s.", ids, gate, path)
		case "undecided":
			msg = fmt.Sprintf("- Inconclusive reviews: %s. Supply the missing evidence and run %s rereview %s.", ids, gate, path)
		default:
			msg = fmt.Sprintf("- Missing verdicts: %s. Run %s rereview %s.", ids, gate, path)
		}
		lines = append(lines, msg)
	}
	lines = append(lines, "Use finish --unverified '<reason>' only for unavailable reviewers. Explain in the PR.")
	return strings.Join(lines, "\n")
}

func (r reviewRun) atFinish(unverified string) object {
	var blockers []reason
	l, err := r.update(func(l *ledger) error {
		blockers = r.project(l, "").blockers()
		entry := object{"at": core.Timestamp(), "would_stop": blockers}
		if unverified != "" {
			entry["unverified"] = core.Sanitize(unverified, 500)
		}
		l.Finish = entry
		return nil
	})
	result := object{"ledger": nil, "error": nil}
	if err != nil {
		result["error"] = err.Error()
		l = r.build()
		blockers = l.blockers()
	} else {
		result["ledger"] = filepath.Join(r.dir, ledgerFile)
	}
	verdicts := object{}
	for _, rv := range l.Reviewers {
		verdicts[rv.ID] = nil
		if len(rv.Rounds) > 0 {
			verdicts[rv.ID] = rv.last().Verdict
		}
	}
	notes := []string{}
	for _, n := range l.Notes {
		who := core.Str(n["finding"])
		if who == "" {
			who = core.Str(n["reviewer"])
		}
		notes = append(notes, who+": "+core.Str(n["text"]))
	}
	result["verdicts"], result["count"], result["would_stop"], result["notes"] = verdicts, len(l.Findings), blockers, notes
	return result
}
