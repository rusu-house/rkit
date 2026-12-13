package check

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ai-harness/internal/core"
)

const manifestPath = "claude/hooks/hooks.json"

type hook struct {
	event, command string
	matcher        any
}

func nonempty(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		n, _ := x.Float64()
		return n != 0
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

func entries(v any) ([]any, bool) {
	switch x := v.(type) {
	case []any:
		return x, true
	case map[string]any:
		return nil, len(x) == 0
	case string:
		return nil, x == ""
	}
	return nil, false
}

func eventHooks(name string, raw any) ([]hook, error) {
	shape := fmt.Errorf("%s: invalid %s. Expected an array of groups containing hooks with string commands.", manifestPath, name)
	items, ok := entries(raw)
	if !ok {
		return nil, shape
	}
	var hooks []hook
	for _, item := range items {
		group, ok := item.(map[string]any)
		if !ok {
			return nil, shape
		}
		matcher, ok := group["matcher"]
		if !ok {
			matcher = ""
		}
		value, ok := group["hooks"]
		if !ok {
			continue
		}
		list, ok := entries(value)
		if !ok {
			return nil, shape
		}
		for _, v := range list {
			obj, ok := v.(map[string]any)
			if !ok {
				return nil, shape
			}
			command, ok := obj["command"].(string)
			if _, exists := obj["command"]; exists && !ok {
				return nil, shape
			}
			if name == "SessionStart" && strings.HasSuffix(command, " resume-runs --session-start") {
				command = strings.TrimSuffix(command, " --session-start")
			}
			hooks = append(hooks, hook{name, command, matcher})
		}
	}
	return hooks, nil
}

// The catalog keeps events in manifest order. Repeated keys replace the
// original value in place. A nil result denotes an explicit null.
func readHooks(path string) ([]hook, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var manifest map[string]json.RawMessage
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if manifest == nil {
		return nil, fmt.Errorf("%s: expected object", path)
	}
	raw, exists := manifest["hooks"]
	hooks := []hook{}
	if !exists {
		return hooks, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if tok == nil {
		return nil, nil
	}
	if tok != json.Delim('{') {
		return nil, fmt.Errorf("%s: expected an object of hook events", path)
	}
	var order []string
	values := map[string]any{}
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return nil, err
		}
		event := token.(string)
		if _, seen := values[event]; !seen {
			order = append(order, event)
		}
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		values[event] = v
	}
	for _, event := range order {
		items, err := eventHooks(event, values[event])
		if err != nil {
			return nil, err
		}
		hooks = append(hooks, items...)
	}
	return hooks, nil
}

func shellBin() string { return `"` + core.InstalledBin("$HOME") + `"` }

func (r *runner) hooksSync() (outcome, error) {
	value, err := core.ReadJSON(filepath.Join(r.root, "claude/settings.json"))
	if err != nil {
		return fail, err
	}
	settings, _ := value.(map[string]any)
	hooks, err := readHooks(filepath.Join(r.root, manifestPath))
	if err != nil {
		return fail, err
	}
	names, err := r.commands()
	if err != nil {
		return fail, err
	}
	available := map[string]bool{}
	for _, name := range names {
		available[shellBin()+" "+name] = true
	}
	var issues []string
	if nonempty(settings["hooks"]) {
		issues = append(issues, "Remove hooks from claude/settings.json. The plugin already runs claude/hooks/hooks.json.")
	}
	if len(hooks) == 0 {
		issues = append(issues, "No hooks defined in claude/hooks/hooks.json")
	}
	for _, h := range hooks {
		if !available[h.command] {
			issues = append(issues, "Hook not registered in Go: "+h.command)
		}
	}
	status, _ := settings["statusLine"].(map[string]any)
	if command, ok := status["command"].(string); ok && !available[command] {
		issues = append(issues, "claude/settings.json: statusLine must use a registered command from the installed binary: "+command)
	}
	if len(issues) > 0 {
		return fail, errors.New(strings.Join(issues, "\n"))
	}
	r.print(r.out, "Verified %d Claude plugin hook definitions.", len(hooks))
	return pass, nil
}
