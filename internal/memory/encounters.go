package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"rkit/internal/args"
	"rkit/internal/core"
	"slices"
	"strconv"
	"strings"
)

func (s *state) hasIncident(issue, task string) bool {
	return slices.ContainsFunc(s.Ledger, func(i incident) bool { return i.Issue == issue && i.Task == task })
}

func (s *state) hasExposure(issue, task string) bool {
	return slices.ContainsFunc(s.Exposures, func(e exposure) bool { return e.Issue == issue && e.Task == task })
}

// A pseudonymous reference can only resolve an exposure already recorded
// under the same issue and project. Never hash an unknown reference again.
func (s *state) taskID(issue, value string) (string, error) {
	literal := core.Digest(value)
	task, ref := strings.CutPrefix(value, "hash:")
	if !ref {
		return literal, nil
	}
	// Preserve previously recorded literal IDs starting with "hash:".
	if s.hasExposure(issue, literal) || s.hasIncident(issue, literal) {
		if s.hasExposure(issue, task) {
			return "", errInvalid
		}
		return literal, nil
	}
	if len(task) != sha256.Size*2 {
		return "", errInvalid
	}
	if _, err := hex.DecodeString(task); err != nil || !s.hasExposure(issue, task) {
		return "", errInvalid
	}
	return task, nil
}

func (s *state) retro(p project, a args.Args) error {
	evidence := a.Get("--evidence")
	if !slices.Contains([]string{"history", "test", "reproduction"}, evidence) {
		return errInvalid
	}
	list, err := candidates(p.root)
	if err != nil {
		return err
	}
	source := a.Get("--candidate")
	if !slices.ContainsFunc(list, func(c Candidate) bool { return c.ID == source }) {
		return errInvalid
	}
	issue := a.Get("--issue")
	task, err := s.taskID(issue, a.Get("--task-id"))
	if err != nil {
		return err
	}
	// Bind additional sources even when the incident was recorded earlier.
	key := core.Digest(issue + "/" + source)
	if s.Bindings == nil {
		s.Bindings = map[string]string{}
	}
	if prev := s.Bindings[key]; prev != "" && prev != task {
		return errInvalid
	}
	s.Bindings[key] = task
	if s.hasIncident(issue, task) {
		return nil
	}
	s.Ledger = append(s.Ledger, incident{issue, task, timestamp(), source, evidence})
	for j, e := range s.Exposures {
		if e.Issue == issue && e.Task == task {
			s.Exposures[j].Assessed = true
		}
	}
	return nil
}

func (s *state) observe(a args.Args) error {
	issue := a.Get("--issue")
	task, err := s.taskID(issue, a.Get("--task-id"))
	if err != nil {
		return err
	}
	outcome := a.Get("--outcome")
	if !slices.Contains([]string{"pass", "incident", "pending"}, outcome) {
		return errInvalid
	}
	// Only a confirmed incident can be assessed as one. An existing
	// incident cannot be downgraded to a pass or a pending result.
	if s.hasIncident(issue, task) != (outcome == "incident") {
		return errInvalid
	}
	e := exposure{Issue: issue, Task: task, At: timestamp(), Assessed: outcome != "pending"}
	if raw := a.Get("--seconds"); raw != "" {
		n, err := strconv.ParseFloat(raw, 64)
		if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return errInvalid
		}
		e.Seconds = &n
	}
	for j, old := range s.Exposures {
		if old.Issue == e.Issue && old.Task == e.Task {
			if old.Assessed && !e.Assessed {
				return errInvalid
			}
			e.At = old.At
			if e.Seconds == nil {
				e.Seconds = old.Seconds
			}
			s.Exposures[j] = e
			return nil
		}
	}
	s.Exposures = append(s.Exposures, e)
	return nil
}
