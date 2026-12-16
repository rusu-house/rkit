// Package config resolves the same settings for launch, dispatch and installation.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"rkit/internal/agent"
	"rkit/internal/core"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"
)

type object = map[string]any

func Pointer() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(base) {
		base = filepath.Join(os.Getenv("HOME"), ".config")
	}
	return filepath.Join(base, "rkit/config-path.json")
}

func explicitPath(path string) (string, error) {
	raw := path
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		raw = os.Getenv("HOME") + raw[1:]
	}
	if !filepath.IsAbs(raw) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		raw = cwd + "/" + raw
	}
	// Resolve links before "..", including when part of the destination is absent.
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
			return "", readError(path, err)
		}
	}
	return root, nil
}

func SetExplicit(paths []string) error {
	if slices.Contains(paths, "") {
		return errors.New("Missing value for --config")
	}
	if len(paths) == 0 {
		return nil
	}
	path, err := explicitPath(paths[len(paths)-1])
	if err != nil {
		return err
	}
	return os.Setenv("RKIT_CONFIG", path)
}

func BeforePointer() (string, error) {
	if path := os.Getenv("RKIT_CONFIG"); path != "" {
		return explicitPath(path)
	}
	path := filepath.Join(os.Getenv("RKIT_ROOT"), "rkit.local.json")
	if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() {
		return path, nil
	}
	return "", nil
}

func Path() (string, error) {
	if p, err := BeforePointer(); p != "" || err != nil {
		return p, err
	}
	p := Pointer()
	if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
		return "", nil
	}
	value, err := core.ReadJSON(p)
	if err != nil {
		return "", fmt.Errorf("Invalid config pointer %s: %w", p, err)
	}
	path := core.Str(core.Obj(value)["config_path"])
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%s: config_path must be absolute", p)
	}
	return path, nil
}
func readError(path string, err error) error {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		s := errno.Error()
		err = fmt.Errorf("%s: %s%s (os error %d)", path, strings.ToUpper(s[:1]), s[1:], errno)
	}
	return fmt.Errorf("Cannot read configuration: %w", err)
}

func Read(path string) (any, error) {
	value, err := core.ReadJSON(path)
	if err != nil {
		return nil, readError(path, err)
	}
	return value, nil
}
func Load() (object, error) {
	p, err := Path()
	if err != nil {
		return nil, err
	}
	if p == "" {
		return object{}, nil
	}
	v, err := Read(p)
	if err != nil {
		return nil, err
	}
	return normalize(core.Obj(v))
}
func Orchestrator(local object) object {
	if v := core.Obj(local["orchestrator"]); v != nil {
		return v
	}
	return object{"agent": agent.Default()}
}

func Require(v any) error {
	if agent.Lookup(core.Str(v)).ID != "" {
		return nil
	}
	names := strings.Join(agent.Names(), " or ")
	switch v {
	case "", nil:
		return errors.New("Missing agent. Choose " + names)
	}
	if s, ok := v.(string); ok {
		return fmt.Errorf("Unsupported agent '%s'. Choose %s.", s, names)
	}
	b, _ := json.Marshal(v)
	return fmt.Errorf("Agent %s must be a string. Choose %s.", b, names)
}

func selection(v any, label string) (object, error) {
	m := core.Obj(v)
	if s, ok := v.(string); ok {
		m = object{"agent": s}
	}
	if m == nil || !known(m, "agent", "model", "effort") {
		return nil, fmt.Errorf("%s accepts only agent, model, and effort", label)
	}
	if err := Require(m["agent"]); err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	for _, key := range []string{"model", "effort"} {
		if val, ok := m[key]; ok && strings.TrimSpace(core.Str(val)) == "" {
			return nil, fmt.Errorf("%s.%s must be a nonempty string", label, key)
		}
	}
	if val, ok := m["effort"]; ok && !slices.Contains([]string{"minimal", "low", "medium", "high", "xhigh", "max"}, core.Str(val)) {
		return nil, fmt.Errorf("%s.effort has an unsupported value", label)
	}
	return m, nil
}

func known(m object, allowed ...string) bool {
	for key := range m {
		if !slices.Contains(allowed, key) {
			return false
		}
	}
	return true
}

var profiles = map[string]string{"planner": "plan", "integrator": "integrate", "investigator": "investigate", "implementer": "implement", "migrator": "migrate", "reviewer": "review", "ci-manager": "monitor", "advisor": "advise"}

func normalize(data object) (object, error) {
	if data == nil || !known(data, "orchestrator", "workers", "review_selection", "measured_routes", "read_mcp_servers", "package_hosts", "components") {
		return nil, errors.New("Invalid config. Allowed keys: orchestrator, workers, review_selection, measured_routes, read_mcp_servers, package_hosts, components")
	}
	if v, ok := data["components"]; ok {
		if err := validateComponents(v); err != nil {
			return nil, err
		}
	}
	if v, ok := data["read_mcp_servers"]; ok && !list(v, mcpServer) {
		return nil, errors.New("Set read_mcp_servers to an array of MCP server names or \"*\" for all")
	}
	if v, ok := data["package_hosts"]; ok && !list(v, packageHost) {
		return nil, errors.New("package_hosts must list hostnames such as registry.npmjs.org or *.example.com. Exclude github.com.")
	}
	if v, ok := data["orchestrator"]; ok {
		choice, err := selection(v, "orchestrator")
		if err != nil {
			return nil, err
		}
		data["orchestrator"] = choice
	}
	workers := object{}
	if v, ok := data["workers"]; ok {
		var err error
		if workers, err = workerSeats(core.Obj(v)); err != nil {
			return nil, err
		}
	}
	data["workers"] = workers
	if v, ok := data["review_selection"]; ok {
		if err := validateReviewSelection(v, core.Array(workers["reviewer"])); err != nil {
			return nil, err
		}
	}
	if v, ok := data["measured_routes"]; ok {
		if err := validateRoutes(v, workers); err != nil {
			return nil, err
		}
	}
	return data, nil
}

func list(v any, valid func(string) bool) bool {
	return core.Array(v) != nil && !slices.ContainsFunc(core.Array(v), func(item any) bool { return !valid(core.Str(item)) })
}

func mcpServer(name string) bool {
	return strings.TrimSpace(name) != "" && strings.IndexFunc(name, unicode.IsControl) < 0
}

func workerSeats(roles object) (object, error) {
	unknown := errors.New("Unknown role in workers")
	if roles == nil {
		return nil, unknown
	}
	_, singular := roles["reviewer"]
	if _, plural := roles["reviewers"]; singular && plural {
		return nil, errors.New("Set either workers.reviewer or workers.reviewers")
	}
	workers := object{}
	for _, role := range core.SortedKeys(roles) {
		name := role
		if role == "reviewers" {
			name = "reviewer"
		}
		if profiles[name] == "" {
			return nil, unknown
		}
		choices, ok := roles[role].([]any)
		if !ok {
			if role == "reviewers" {
				return nil, errors.New("workers.reviewers must be a nonempty array")
			}
			choices = []any{roles[role]}
		}
		if len(choices) == 0 || (len(choices) != 1 && name != "reviewer" && name != "advisor") {
			return nil, fmt.Errorf("workers.%s requires one agent. Only reviewer and advisor allow multiple agents.", role)
		}
		for i, item := range choices {
			seat, err := selection(item, "workers."+role)
			if err != nil {
				return nil, err
			}
			choices[i] = seat
		}
		workers[name] = choices
	}
	return workers, nil
}

func validateReviewSelection(v any, reviewers []any) error {
	if v != "all" && v != "one-or-all" {
		return errors.New("review_selection must be all or one-or-all")
	}
	if v == "all" {
		return nil
	}
	seen := map[string]bool{}
	for _, seat := range reviewers {
		seen[core.Str(core.Obj(seat)["agent"])] = true
	}
	if len(seen) == 0 || len(seen) != len(reviewers) {
		return errors.New("one-or-all requires workers.reviewers with one entry per agent")
	}
	return nil
}

var labelPattern = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9-]*$")

func packageHost(text string) bool {
	host, port, found := strings.Cut(text, ":")
	if found {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || port[0] == '0' {
			return false
		}
	}
	host = strings.ToLower(host)
	if host == "github.com" || strings.HasSuffix(host, ".github.com") {
		return false
	}
	labels := strings.Split(strings.TrimPrefix(host, "*."), ".")
	for _, part := range labels {
		if !labelPattern.MatchString(part) || strings.HasSuffix(part, "-") {
			return false
		}
	}
	return len(labels) >= 2
}
