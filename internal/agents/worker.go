package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/adapter"
	"rkit/internal/config"
	"rkit/internal/core"
	"slices"
	"strings"
)

type object = map[string]any

func str(v any) string { s, _ := v.(string); return s }
func truth(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case json.Number:
		n, _ := v.Float64()
		return n != 0
	case []any:
		return len(v) > 0
	case object:
		return len(v) > 0
	}
	return v != 0 && v != 0.0
}

type workerAdapter struct {
	usageEvent  string
	batch       func([]string) []string
	report      func([]byte) string
	environment func(bool) (map[string]string, error)
	permissions func(launch, string) ([]string, error)
}

var workers = adapter.Bindings[workerAdapter]{}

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

// Resolve every existing component, including links before "..". A missing
// checkout may be created later. A dangling link cannot safely name it.
func absolute(path string) (string, error) {
	raw := path
	if path == "~" || strings.HasPrefix(path, "~/") {
		raw = os.Getenv("HOME") + path[1:]
	}
	if !filepath.IsAbs(raw) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		raw = cwd + "/" + raw
	}
	root := "/"
	for _, part := range strings.Split(raw, "/") {
		if part == "" || part == "." {
			continue
		}
		root = filepath.Join(root, part)
		info, err := os.Lstat(root)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			root, err = filepath.EvalSymlinks(root)
		}
		if err != nil {
			return "", fmt.Errorf("%s: %w", path, err)
		}
	}
	return root, nil
}

func resolved(path string) string {
	if real, err := absolute(path); err == nil {
		return real
	}
	return path
}

func isDir(path string) bool { info, e := os.Stat(path); return e == nil && info.IsDir() }
func within(path, root string) bool {
	return path == root || strings.HasPrefix(path, strings.TrimRight(root, "/")+"/")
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
	target, err := workers.Require(str(route["kind"]))
	if err != nil {
		return nil, err
	}
	l := launch{role: route, dir: dir, copy: worker["private_review_copy"] == true, writer: truth(route["write"])}
	for _, path := range []string{str(worker["cwd"]), repo} {
		root, err := absolute(path)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(l.roots, root) {
			l.roots = append(l.roots, root)
		}
	}
	if l.copy && (route["role"] != "reviewer" || len(l.roots) < 2 || !within(l.roots[0], dir) || filepath.Base(l.roots[0]) != "checkout") {
		return nil, errors.New("Invalid saved review copy path")
	}
	return target.permissions(l, str(worker["assignment_id"]))
}
