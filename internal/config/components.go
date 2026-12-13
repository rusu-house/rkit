package config

import (
	"errors"
	"fmt"
	"os"
)

type Component string

const (
	ReviewGate      Component = "review-gate"
	PRExplain       Component = "pr-explain-nudge"
	CoordinatorStop Component = "coordinator-stop"
	WorkerReap      Component = "worker-reap"
)

// Hooks only consult the components section. A malformed switch must not
// disable a check, even when the legacy environment variable says to.
func (c Component) Mode() string {
	path, err := Path()
	if err == nil && path != "" {
		var data any
		data, err = Read(path)
		if components, exists := obj(data)["components"]; exists {
			if problem := validateComponents(components); problem != nil {
				err = fmt.Errorf("Invalid configuration %s: %w", path, problem)
			} else if mode := str(obj(components)[string(c)]); mode != "" {
				return mode
			}
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n  %s stays on until you fix the configuration.\n", err, c)
		return "on"
	}
	var off bool
	switch c {
	case ReviewGate:
		off = os.Getenv("AI_HARNESS_REVIEW_GATE") == "0"
	case PRExplain:
		off = os.Getenv("AI_HARNESS_PR_EXPLAIN") == "0"
	case CoordinatorStop:
		off = os.Getenv("AI_HARNESS_COORDINATOR_STOP") == "off"
	case WorkerReap:
		off = os.Getenv("AI_HARNESS_WORKER_REAP") == "off"
	}
	if off {
		return "off"
	}
	return "on"
}

func validateComponents(v any) error {
	m := obj(v)
	if m == nil {
		return errors.New("Map each component name to on, shadow, or off")
	}
	for _, id := range keys(m) {
		switch Component(id) {
		case ReviewGate, PRExplain, CoordinatorStop, WorkerReap:
		default:
			return fmt.Errorf("components.%s cannot be configured. Choose review-gate, pr-explain-nudge, coordinator-stop, or worker-reap.", id)
		}
		switch m[id] {
		case "on", "off":
		case "shadow":
			if Component(id) == WorkerReap {
				return fmt.Errorf("components.%s cannot block actions. Use on or off.", id)
			}
		default:
			if Component(id) == WorkerReap {
				return fmt.Errorf("components.%s must be on or off", id)
			}
			return fmt.Errorf("components.%s must be on, shadow, or off", id)
		}
	}
	return nil
}
