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
	BashGuard       Component = "bash-guard"
	StopChecks      Component = "stop-checks"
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
	if err != nil && c == StopChecks {
		fmt.Fprintf(os.Stderr, "%v\n  %s stays in shadow until you fix the configuration.\n", err, c)
		return "shadow"
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n  %s stays on until you fix the configuration.\n", err, c)
		return "on"
	}
	var off bool
	switch c {
	case ReviewGate:
		off = os.Getenv("RKIT_REVIEW_GATE") == "0"
	case PRExplain:
		off = os.Getenv("RKIT_PR_EXPLAIN") == "0"
	case CoordinatorStop:
		off = os.Getenv("RKIT_COORDINATOR_STOP") == "off"
	case WorkerReap:
		off = os.Getenv("RKIT_WORKER_REAP") == "off"
	case BashGuard:
		if mode := os.Getenv("RKIT_BASH_GUARD"); mode == "off" || mode == "shadow" {
			return mode
		}
	case StopChecks:
		if mode := os.Getenv("RKIT_STOP_CHECKS"); mode == "on" || mode == "off" {
			return mode
		}
		return "shadow"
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
		case ReviewGate, PRExplain, CoordinatorStop, WorkerReap, BashGuard, StopChecks:
		default:
			return fmt.Errorf("components.%s cannot be configured. Choose review-gate, pr-explain-nudge, coordinator-stop, worker-reap, bash-guard, or stop-checks.", id)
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
