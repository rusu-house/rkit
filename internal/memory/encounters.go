package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"rkit/internal/core"
	"slices"
	"strings"
)

// Manual recall and hook encounters use the same eligibility and diff checks.
func (p project) matchingRules(personal bool, failure, file string) (map[string]rule, error) {
	matched := map[string]rule{}
	err := p.store(personal, false, func(s *state) error {
		byPath := map[string][]string{}
		for id, r := range s.Rules {
			if !r.Enabled || advice[id] == "" || r.TextHash != core.Digest(advice[id]) || personal != (id == "prefer-tests") {
				continue
			}
			if failure != "" {
				if r.Path == "" && r.Failure == failure {
					matched[id] = r
				}
			} else if r.Failure == "" && r.Path != "" && (file == "" || core.Digest(file) == r.Path) {
				byPath[r.Path] = append(byPath[r.Path], id)
			}
		}
		changed, err := p.changed(byPath)
		if err != nil {
			return err
		}
		for path, match := range changed {
			if match {
				for _, id := range byPath[path] {
					matched[id] = s.Rules[id]
				}
			}
		}
		return nil
	})
	return matched, err
}

// A pseudonymous reference can only resolve an exposure already recorded
// under the same issue and project. Never hash an unknown reference again.
func (s *state) taskID(issue, value string) (string, error) {
	task, ref := strings.CutPrefix(value, "hash:")
	if !ref {
		return core.Digest(value), nil
	}
	// Preserve previously recorded literal IDs starting with "hash:".
	literal := core.Digest(value)
	known := slices.ContainsFunc(s.Exposures, func(e exposure) bool { return e.Issue == issue && e.Task == literal }) ||
		slices.ContainsFunc(s.Ledger, func(i incident) bool { return i.Issue == issue && i.Task == literal })
	if known {
		if slices.ContainsFunc(s.Exposures, func(e exposure) bool { return e.Issue == issue && e.Task == task }) {
			return "", invalid
		}
		return literal, nil
	}
	if len(task) != sha256.Size*2 {
		return "", invalid
	}
	if _, err := hex.DecodeString(task); err != nil {
		return "", invalid
	}
	for _, e := range s.Exposures {
		if e.Issue == issue && e.Task == task {
			return task, nil
		}
	}
	return "", invalid
}
