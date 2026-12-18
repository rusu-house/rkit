package worker

import (
	"errors"
	"os"
	"path/filepath"
	"rkit/internal/agent"
	"rkit/internal/config"
	"rkit/internal/core"
	"slices"
)

type object = map[string]any

type workerAdapter struct {
	requiresInlineDiff bool
	native             func(route object, dir, tree, prompt string, invoke func([]string, string) (string, error)) (string, error)
	usageEvent         string
	batch              func([]string) []string
	report             func([]byte) string
	environment        func(bool) (map[string]string, error)
	permissions        func(launch, string) ([]string, error)
}

var workers = agent.Bindings[workerAdapter]{}

// RequiresInlineDiff reports whether the reviewer lacks direct checkout access.
func RequiresInlineDiff(kind string) bool {
	host, err := workers.Require(kind)
	return err != nil || host.requiresInlineDiff
}

func PaneEnv(kind string, prepared bool) (map[string]string, error) {
	worker, err := workers.Require(kind)
	if err != nil {
		return nil, err
	}
	if worker.environment == nil {
		return map[string]string{}, nil
	}
	return worker.environment(prepared)
}

type launch struct {
	role   object
	dir    string
	roots  []string
	copy   bool
	writer bool
}

func (l launch) summary(data object) error {
	path := filepath.Join(l.dir, ".role-scope.json")
	if data != nil {
		return core.AtomicJSON(path, data)
	}
	if _, err := os.Stat(path); err == nil {
		return os.Remove(path)
	}
	return nil
}

// WorkerArgs prepares the per-run policy before Herdr can start a worker.
func WorkerArgs(route object, dir, repo string, worker object) ([]string, error) {
	if err := config.Require(route["kind"]); err != nil {
		return nil, err
	}
	target, err := workers.Require(core.Str(route["kind"]))
	if err != nil {
		return nil, err
	}
	l := launch{role: route, dir: dir, copy: worker["private_review_copy"] == true, writer: core.Truth(route["write"])}
	for _, path := range []string{core.Str(worker["cwd"]), repo} {
		root, err := core.Absolute(path)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(l.roots, root) {
			l.roots = append(l.roots, root)
		}
	}
	if l.copy && (route["role"] != "reviewer" || len(l.roots) < 2 || !core.Within(dir, l.roots[0]) || filepath.Base(l.roots[0]) != "checkout") {
		return nil, errors.New("Invalid saved review copy path")
	}
	return target.permissions(l, core.Str(worker["assignment_id"]))
}
