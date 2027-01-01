package memory

import (
	"path/filepath"
	"rkit/internal/args"
	"rkit/internal/core"
	"slices"
	"strconv"
)

func validScope(issue string, personal bool) bool {
	return advice[issue] != "" && personal == (issue == "prefer-tests")
}

// changeRule releases the store while the user decides. A terminal can remain
// idle indefinitely, and other commands must still be able to use the store.
func (p project) changeRule(op string, a args.Args, confirm func(string) bool) error {
	issue, personal := a.Get("--issue"), a.Has("--personal")
	var before rule
	var exists bool
	err := p.store(personal, false, func(s *state) error {
		before, exists = s.Rules[issue]
		confirmed := personal || slices.ContainsFunc(s.Ledger, func(i incident) bool { return i.Issue == issue })
		if op == "approve" && !confirmed || op != "approve" && !exists {
			return errInvalid
		}
		return nil
	})
	if err != nil {
		return err
	}
	scope := "repository " + strconv.Quote(p.root)
	if personal {
		scope = "personal (all repositories)"
	}
	summary := op + " " + scope + " [" + issue + "] " + advice[issue]
	r := before
	if op == "approve" {
		var effect string
		if r, effect, err = approvedRule(a); err != nil {
			return err
		}
		summary += effect
	}
	if !confirm(summary) {
		return errInvalid
	}
	return p.store(personal, true, func(s *state) error {
		if current, ok := s.Rules[issue]; ok != exists || current != before {
			return errInvalid
		}
		switch op {
		case "approve":
			r.At = timestamp()
			s.Rules[issue] = r
		case "disable":
			r.Enabled = false
			s.Rules[issue] = r
		case "delete":
			delete(s.Rules, issue)
		}
		return nil
	})
}

// approvedRule also describes when the rule applies, for the confirmation.
func approvedRule(a args.Args) (rule, string, error) {
	issue, path, failure := a.Get("--issue"), a.Get("--path"), a.Get("--failure")
	if (path == "") == (failure == "") {
		return rule{}, "", errInvalid
	}
	r := rule{Enabled: true, Failure: failure, TextHash: core.Digest(advice[issue])}
	if path == "" {
		return r, " failure=" + failure, nil
	}
	if !filepath.IsLocal(path) || path == "." || filepath.Clean(path) != path {
		return rule{}, "", errInvalid
	}
	r.Path = core.Digest(path)
	return r, " file=" + strconv.Quote(path), nil
}

// Look up only the condition requested: a failure or the current file changes.
func (p project) match(failure string) ([]string, error) {
	hints := []string{}
	for _, personal := range []bool{false, true} {
		err := p.store(personal, false, func(s *state) error {
			byPath := map[string][]string{}
			for issue, r := range s.Rules {
				if !r.Enabled || !validScope(issue, personal) || r.TextHash != core.Digest(advice[issue]) {
					continue
				}
				if failure != "" && r.Path == "" && r.Failure == failure {
					hints = append(hints, advice[issue])
				}
				if failure == "" && r.Failure == "" && r.Path != "" {
					byPath[r.Path] = append(byPath[r.Path], advice[issue])
				}
			}
			changed, err := p.changed(byPath)
			if err != nil {
				return err
			}
			for path := range changed {
				hints = append(hints, byPath[path]...)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	slices.Sort(hints)
	return hints, nil
}
