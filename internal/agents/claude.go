package agents

import (
	"ai-harness/internal/adapter"
	"ai-harness/internal/core"
	"ai-harness/internal/worker"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func roleFlags(args []string, role object, fields ...string) []string {
	for _, k := range fields {
		if value := str(role[k]); value != "" {
			args = append(args, "--"+k, value)
		}
	}
	return args
}
func (l launch) claude(assignment string) ([]string, error) {
	declared := str(l.role["settings"])
	if l.copy && (l.writer || declared != "") {
		return nil, errors.New("Review copies require generated read-only settings")
	}
	path := filepath.Join(l.dir, ".role-settings.json")
	var server object
	var err error
	if declared == "" {
		server, err = l.generate(path)
	} else {
		path, err = l.declared(declared, path)
	}
	if err != nil {
		return nil, err
	}
	if _, err := validateSettings(path, l.writer); err != nil {
		return nil, err
	}
	args := []string{"--settings", path, "--permission-mode", "dontAsk"}
	servers := object{}
	channel := truth(l.role["claude_channel"])
	if channel {
		if assignment == "" {
			return nil, errors.New("Claude Code Channel requires an assignment ID")
		}
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		dir, err := absolute(l.dir)
		if err != nil {
			return nil, err
		}
		servers["ai-harness-inbox"] = object{"command": exe, "args": []string{"claude-channel", dir, assignment}}
	}
	if server != nil {
		servers["ai-harness"] = server
	}
	if len(servers) > 0 {
		data, err := core.EncodeJSON(object{"mcpServers": servers}, false)
		if err != nil {
			return nil, err
		}
		args = append(args, "--mcp-config", strings.TrimSpace(string(data)))
	}
	if channel {
		args = append(args, "--dangerously-load-development-channels", "server:ai-harness-inbox")
	}
	args = roleFlags(args, l.role, "agent", "model", "effort")
	if l.copy {
		args = append(args, "--setting-sources", "user")
	}
	return args, nil
}

func validateSettings(path string, write bool) (object, error) {
	label := "role settings file " + path
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s does not exist", label)
	}
	value, err := core.ReadJSON(path)
	if err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", label, err)
	}
	data, _ := value.(object)
	permissions, ok := data["permissions"].(object)
	if !ok {
		return nil, fmt.Errorf("%s has no permissions object", label)
	}
	edit := false
	for _, key := range []string{"allow", "deny", "ask"} {
		if !truth(permissions[key]) {
			continue
		}
		rules, ok := permissions[key].([]any)
		if !ok {
			return nil, fmt.Errorf("%s: permissions.%s must be a list", label, key)
		}
		for _, item := range rules {
			rule := str(item)
			tool, scope, _ := strings.Cut(rule, "(")
			switch tool {
			case "Edit", "Write", "MultiEdit":
				edit = edit || key == "allow"
			case "Read", "NotebookEdit":
			default:
				continue
			}
			if strings.HasPrefix(scope, "/") && !strings.HasPrefix(scope, "//") {
				part, _, _ := strings.Cut(scope[1:], "/")
				part = strings.TrimRight(part, ")")
				if part != "" && part != "*" && part != "**" && isDir("/"+part) {
					return nil, fmt.Errorf("%s: %s is relative to the settings file. Use // for an absolute path.", label, rule)
				}
			}
		}
	}
	if write && !edit {
		return nil, fmt.Errorf("%s: allow Edit or Write for a writer using dontAsk", label)
	}
	return data, nil
}

func watcher() (string, error) {
	if home := os.Getenv("HOME"); filepath.IsAbs(home) {
		path := core.InstalledBin(home)
		if core.IsRkit(path) {
			return filepath.EvalSymlinks(path)
		}
	}
	return os.Executable()
}

func (l launch) declared(name, target string) (string, error) {
	if err := l.summary(nil); err != nil {
		return "", err
	}
	path := core.ExpandHome(name)
	if !filepath.IsAbs(path) {
		path = filepath.Join(os.Getenv("AI_HARNESS_ROOT"), "claude/agents", path)
	}
	if l.role["role"] != "ci-manager" || name != "ci-manager-settings.json" {
		return path, nil
	}
	settings, err := validateSettings(path, false)
	if err != nil {
		return "", err
	}
	permissions := settings["permissions"].(object)
	allow, ok := permissions["allow"].([]any)
	if !ok {
		return "", errors.New("invalid CI allow rules")
	}
	exe, err := watcher()
	if err != nil {
		return "", err
	}
	for i, rule := range allow {
		for _, action := range []string{"watch", "threads"} {
			switch rule {
			case "Bash(*/ai-harness pr " + action + " *)", "Bash(*/rkit pr " + action + " *)":
				allow[i] = "Bash(" + worker.Quote(exe) + " pr " + action + " *)"
			case "Bash(*/ai-harness pr-watch " + action + " *)", "Bash(*/pr_watch.py " + action + " *)", "Bash(*/rkit pr-watch " + action + " *)":
				allow[i] = "Bash(" + worker.Quote(exe) + " pr-watch " + action + " *)"
			}
		}
	}
	if len(l.roots) > 1 {
		for _, rule := range rules("Read", l.roots[1]) {
			allow = append(allow, rule)
		}
	}
	deny, ok := permissions["deny"].([]any)
	if !ok {
		return "", errors.New("invalid CI deny rules")
	}
	for _, rule := range secrets() {
		deny = append(deny, rule)
	}
	permissions["allow"], permissions["deny"] = allow, deny
	return target, core.AtomicJSON(target, settings)
}

func init() {
	workers.Register(adapter.Claude, workerAdapter{
		batch: func(a []string) []string {
			return append(a, "--print", "--output-format", "json", "--no-session-persistence", "--strict-mcp-config", "--setting-sources", "user")
		}, report: claudeReport, permissions: launch.claude, environment: func(prepared bool) (map[string]string, error) {
			env := map[string]string{"DISABLE_AUTOUPDATER": "1"}
			if prepared {
				env[adapter.Lookup(adapter.Claude).SandboxEnv] = "1"
			}
			return env, nil
		}})
}

func claudeReport(data []byte) string {
	var r struct {
		Type, Subtype, Result string
		Failed                *bool `json:"is_error"`
	}
	if json.Unmarshal(data, &r) != nil || r.Type != "result" || r.Subtype != "success" || r.Failed == nil || *r.Failed {
		return ""
	}
	return r.Result
}
