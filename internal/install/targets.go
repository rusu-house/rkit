package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"rkit/internal/agent"
	"rkit/internal/config"
	"rkit/internal/core"
)

type installer struct {
	project   projectLayout
	userDir   func(home string) string
	apply     func(installation, *plan) error
	prepare   func(home, share, version string) (func() error, error)
	tracks    func(string) bool
	block     marks
	learnings func() string
}

var installers = agent.Bindings[installer]{}
var assetRenderers = map[string]func([]byte, string) ([]byte, error){}

// Pin the exact set saved by the previous binary. A release may have added
// another adapter to "all" since the original installation.
func selectedAgents(names []string) ([]string, error) {
	names = slices.Clone(names)
	slices.Sort(names)
	const invalid = "Invalid update targets. Run rkit install again."
	if len(names) == 0 {
		return nil, errors.New(invalid)
	}
	for i, name := range names {
		if _, err := installers.Require(name); err != nil || i > 0 && names[i-1] == name {
			return nil, errors.New(invalid)
		}
	}
	return names, nil
}

func (o options) kinds() ([]string, error) {
	// Updates name the agents explicitly. Their settings must still be usable
	// at launch. Keep explicit removal available for broken installations.
	var cfg object
	if !o.remove || o.agent == "configured" {
		var err error
		cfg, err = config.Load()
		if err != nil {
			return nil, err
		}
	}
	switch o.agent {
	case "all":
		return agent.BuiltIn(), nil
	case "configured":
		return configuredAgents(cfg)
	case "":
		return nil, errors.New("Missing agent. Choose configured, " + agentNames + ", or all.")
	default:
		if strings.Contains(o.agent, ",") {
			return selectedAgents(strings.Split(o.agent, ","))
		}
		if config.Require(o.agent) == nil {
			return []string{o.agent}, nil
		}
		return nil, fmt.Errorf("Unsupported agent '%s'. Choose configured, "+agentNames+", or all.", o.agent)
	}
}

// A missing pointer can be restored from the profile. Validate those
// settings even when the caller has explicitly pinned the update targets.
func (o options) restoreTargets(path string, selected []string) ([]string, error) {
	cfg, err := config.LoadFile(path)
	if err != nil {
		return nil, err
	}
	if o.agent == "configured" {
		return configuredAgents(cfg)
	}
	return selected, nil
}

func configuredAgents(cfg object) ([]string, error) {
	selected := map[string]bool{core.Str(config.Orchestrator(cfg)["agent"]): true}
	source, err := core.DecodeJSON(bundled(config.Registry))
	if err != nil {
		return nil, err
	}
	reg := source
	path := filepath.Join(os.Getenv("RKIT_ROOT"), config.Registry)
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		reg, err = core.ReadJSON(path)
		if err != nil {
			return nil, registryError(err)
		}
	}
	active := map[string]bool{}
	for _, role := range core.Obj(core.Obj(source)["roles"]) {
		active[core.Str(core.Obj(role)["profile"])] = true
	}
	for _, profile := range core.SortedKeys(core.Obj(core.Obj(source)["profiles"])) {
		if !active[profile] {
			continue
		}
		seats, err := config.ResolveWith(core.Obj(reg), cfg, path, "", profile, "", "", "")
		if err != nil {
			return nil, registryError(err)
		}
		for _, seat := range seats {
			selected[core.Str(seat["kind"])] = true
		}
	}
	return core.SortedKeys(selected), nil
}

func registryError(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		err = fmt.Errorf("%s: %w", pe.Path, pe.Err)
	}
	return errors.New(strings.TrimSpace(core.Sanitize(err.Error(), 1500)))
}
