package config

import (
	"errors"
	"fmt"
	"os"
	"rkit/internal/core"
)

type Component string

const (
	CoordinatorStop Component = "coordinator-stop"
	WorkerReap      Component = "worker-reap"
	BashGuard       Component = "bash-guard"
	StopChecks      Component = "stop-checks"
)

// Hooks only consult the components section. A malformed switch must not
// disable a check, even when the environment variable says to.
func (c Component) Mode() string {
	path, err := Path()
	if err == nil && path != "" {
		var data any
		data, err = Read(path)
		if components, exists := core.Obj(data)["components"]; exists {
			if problem := validateComponents(components); problem != nil {
				err = fmt.Errorf("Invalid configuration %s: %w", path, problem)
			} else if mode := core.Str(core.Obj(components)[string(c)]); mode != "" {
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
	env := map[Component]string{CoordinatorStop: "RKIT_COORDINATOR_STOP", WorkerReap: "RKIT_WORKER_REAP", BashGuard: "RKIT_BASH_GUARD", StopChecks: "RKIT_STOP_CHECKS"}[c]
	mode := os.Getenv(env)
	if c == BashGuard || c == StopChecks {
		if mode == "on" || mode == "off" {
			return mode
		}
		return "shadow"
	}
	if mode == "off" {
		return "off"
	}
	return "on"
}

func validateComponents(v any) error {
	m := core.Obj(v)
	if m == nil {
		return errors.New("Map each component name to on, shadow, or off")
	}
	for _, id := range core.SortedKeys(m) {
		switch Component(id) {
		case CoordinatorStop, WorkerReap, BashGuard, StopChecks:
		case "review-gate", "pr-explain-nudge":
			return fmt.Errorf("components.%s is no longer supported. Check your review and PR requirements before removing it. See the upgrade instructions in README.md.", id)
		default:
			return fmt.Errorf("Unknown setting components.%s. Remove it. Use coordinator-stop, worker-reap, bash-guard, or stop-checks.", id)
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
