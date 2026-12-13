package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"sort"
	"strings"
)

// Manual recall and hook encounters use the same eligibility and diff checks.
func (p project) matchingRules(personal bool, failure, file string) (map[string]rule, error) {
	matched := map[string]rule{}
	err := p.store(personal, false, func(s *state) error {
		byPath := map[string][]string{}
		for id, r := range s.Rules {
			if !r.Enabled || advice[id] == "" || r.TextHash != digest(advice[id]) || personal != (id == "prefer-tests") {
				continue
			}
			if failure != "" {
				if r.Path == "" && r.Failure == failure {
					matched[id] = r
				}
			} else if r.Failure == "" && r.Path != "" && (file == "" || digest(file) == r.Path) {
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

var unchanged = errors.New("no new encounters")

// encounter records matching repository rules once per task. Session identifiers
// never leave this process in clear text. Without an identifier, avoid guessing
// which task to count. Agent delivery is a separate, explicit opt-in.
func (p project) encounter(failure, file, session string) map[string]rule {
	if failure == "" && file == "" {
		return nil
	}
	matched, err := p.matchingRules(false, failure, file)
	if err != nil || len(matched) == 0 {
		return nil
	}
	if strings.TrimSpace(session) != "" {
		task := digest(session)
		err = p.store(false, true, func(s *state) error {
			added := false
			for id, r := range matched {
				// A concurrent disable, deletion or replacement wins.
				if s.Rules[id] != r {
					delete(matched, id)
					continue
				}
				if slices.ContainsFunc(s.Exposures, func(e exposure) bool { return e.Issue == id && e.Task == task }) {
					continue
				}
				confirmed := slices.ContainsFunc(s.Ledger, func(i incident) bool { return i.Issue == id && i.Task == task })
				s.Exposures = append(s.Exposures, exposure{Issue: id, Task: task, At: timestamp(), Assessed: confirmed})
				added = true
			}
			if !added {
				return unchanged
			}
			return nil
		})
		if err != nil && err != unchanged {
			return nil
		}
	}
	return matched
}

func agentIDs(matched map[string]rule) []string {
	var ids []string
	for id, r := range matched {
		if r.Agent {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// A pseudonymous reference can only resolve an exposure already recorded
// under the same issue and project. Never hash an unknown reference again.
func (s *state) taskID(issue, value string) (string, error) {
	task, ref := strings.CutPrefix(value, "hash:")
	if !ref {
		return digest(value), nil
	}
	// Preserve previously recorded literal IDs starting with "hash:".
	literal := digest(value)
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
