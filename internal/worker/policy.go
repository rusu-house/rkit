package worker

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/config"
	"rkit/internal/core"
	"rkit/internal/shell"
	"rkit/internal/workertools"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

func rules(tool, path string) []string {
	rule := func(path string) string { return tool + "(/" + strings.TrimRight(path, "/") + "/**)" }
	out := []string{rule(path)}
	if real := core.RealPath(path); real != path {
		out = append(out, rule(real))
	}
	return out
}
func secrets() []string {
	paths := SecretPaths()
	for i, path := range paths {
		if strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		paths[i] = "Read(" + path + ")"
	}
	return paths
}

// Linked checkouts can hold the index and common Git directory elsewhere.
func readerRoots(trees []string) ([]string, error) {
	roots := slices.Clone(trees)
	for _, tree := range trees {
		if !core.IsDir(tree) {
			continue
		}
		found := false
		for dir := tree; ; dir = filepath.Dir(dir) {
			if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
				found = true
				break
			}
			if dir == "/" {
				break
			}
		}
		if !found {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cmd := exec.CommandContext(ctx, "git", "rev-parse", "--path-format=absolute", "--git-common-dir", "--absolute-git-dir")
		cmd.Dir = tree
		data, err := cmd.Output()
		cancel()
		if err != nil {
			return nil, fmt.Errorf("Cannot inspect Git directory: %s", tree)
		}
		if !utf8.Valid(data) {
			return nil, errors.New("Cannot read Git directory path")
		}
		paths := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		if len(paths) != 2 {
			return nil, errors.New("Cannot locate Git directory")
		}
		for _, path := range paths {
			if !filepath.IsAbs(path) {
				return nil, errors.New("Cannot resolve absolute Git directory path")
			}
			real, err := core.Absolute(path)
			if err != nil {
				return nil, err
			}
			if !slices.ContainsFunc(roots, func(root string) bool { return core.Within(root, real) }) {
				roots = append(roots, real)
			}
		}
	}
	return roots, nil
}
func cacheDir(name string) string {
	path := filepath.Join(core.StateRoot(), name)
	_ = os.MkdirAll(path, 0777)
	return core.RealPath(path)
}

func names(value any, defaults ...string) []string {
	if value == nil {
		return defaults
	}
	a, _ := value.([]any)
	items := make([]string, 0, len(a))
	for _, v := range a {
		items = append(items, core.Str(v))
	}
	return items
}

func packages(hosts []string, cache string, env, sandbox object) {
	open := func(registry string) bool {
		for _, host := range hosts {
			if registry == host || strings.HasPrefix(host, "*") && strings.HasSuffix(registry, host[1:]) {
				return true
			}
		}
		return false
	}
	if open("index.crates.io") {
		env["CARGO_HOME"] = filepath.Join(cache, "cargo")
	}
	if open("proxy.golang.org") {
		env["GOMODCACHE"] = filepath.Join(cache, "go-mod")
		if macPolicy {
			sandbox["enableWeakerNetworkIsolation"] = true
		}
	}
	env["npm_config_cache"] = filepath.Join(cache, "npm")
	env["UV_CACHE_DIR"] = filepath.Join(cache, "uv")
	env["PIP_CACHE_DIR"] = filepath.Join(cache, "pip")
}

func gate(matcher, exe, action string, flags []string) object {
	words := append([]string{exe, action}, flags...)
	if exe == "" {
		reason := " until rkit is installed at " + core.InstalledBin("~") + ", because the gate must be a file no worker can write."
		if action == "mcp-read-gate" {
			reason = "MCP is closed to workers" + reason
		} else {
			reason = "File edits are closed to workers" + reason + " Write with a shell command instead."
		}
		data, _ := core.EncodeJSON(object{"hookSpecificOutput": object{"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": reason}}, false)
		words = []string{"printf", "%s\\n", strings.TrimSpace(string(data))}
	}
	for i, word := range words {
		words[i] = shell.Quote(word)
	}
	return object{"matcher": matcher, "hooks": []object{{"type": "command", "command": strings.Join(words, " "), "onFailure": "block", "timeout": 10}}}
}

func scratch() string {
	base := os.Getenv("CLAUDE_CODE_TMPDIR")
	if base == "" {
		base = "/tmp"
	}
	return core.RealPath(filepath.Join(base, fmt.Sprintf("claude-%d", os.Getuid())))
}

func uniquePaths(paths []string) []string {
	out := []string{}
	for _, p := range paths {
		if path := core.RealPath(p); !slices.Contains(out, path) {
			out = append(out, path)
		}
	}
	return out
}

func (l launch) generate(path string) (object, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	tree := l.roots[0]
	source, project := tree, tree
	var hosts []string
	env := object{}
	guarded := []string{}
	cache := ""
	switch {
	case l.copy:
		guarded, err = readerRoots(l.roots[1:])
		if err != nil {
			return nil, err
		}
		guarded = append(guarded, filepath.Join(tree, ".git"))
		cache = filepath.Join(filepath.Dir(tree), "cache")
		_ = os.MkdirAll(cache, 0777)
		source, project = l.roots[len(l.roots)-1], ""
	case l.writer:
		cache = cacheDir("cache")
		hosts = names(cfg["package_hosts"], "index.crates.io", "static.crates.io", "proxy.golang.org", "sum.golang.org", "registry.npmjs.org", "pypi.org", "files.pythonhosted.org")
	default:
		cache = cacheDir("cache")
		env["CARGO_TARGET_DIR"] = filepath.Join(cache, "cargo-target", fmt.Sprintf("%x", sha256.Sum256([]byte(tree)))[:16])
		guarded, err = readerRoots(l.roots)
		if err != nil {
			return nil, err
		}
	}
	env["GOCACHE"] = filepath.Join(cache, "go-build")
	artifacts := filepath.Join(l.dir, "artifacts")
	writable := []string{artifacts, cache}
	network := object{"allowLocalBinding": false, "deniedDomains": []string{"*"}}
	sandbox := object{"enabled": true, "failIfUnavailable": true, "allowUnsandboxedCommands": false, "autoAllowBashIfSandboxed": true, "network": network}
	grant := "closed"
	if l.writer {
		registry := cacheDir("packages")
		if len(hosts) > 0 {
			grant = "registries"
			delete(network, "deniedDomains")
			network["allowedDomains"] = hosts
			writable = append(writable, registry)
			packages(hosts, registry, env, sandbox)
		}
	}

	allow := []string{"Read(//**)", "Bash"}
	var open []string
	if l.writer || l.copy {
		allow = append(allow, rules("Edit", tree)...)
		open = append(open, tree)
	}
	allow = append(allow, rules("Edit", artifacts)...)
	allow = append(allow, "WebSearch", "WebFetch")
	open = uniquePaths(append(open, writable...))
	deny := append([]string{"Bash(gh)", "Bash(gh *)", "Bash(git push:*)"}, secrets()...)
	for _, root := range guarded {
		deny = append(deny, rules("Edit", root)...)
	}
	deny = append(deny, "ListMcpResourcesTool", "ReadMcpResourceTool")
	summaryGuard := uniquePaths(guarded)
	if home := os.Getenv("HOME"); filepath.IsAbs(home) {
		dir := filepath.Dir(core.InstalledBin(home))
		deny = append(deny, rules("Edit", dir)...)
		guarded = append(guarded, dir)
	}
	sandbox["filesystem"] = object{"disabled": false, "allowWrite": writable, "denyWrite": guarded}
	var hidden []object
	for _, name := range secretEnv() {
		hidden = append(hidden, object{"name": name, "mode": "deny"})
	}
	sandbox["credentials"] = object{"envVars": hidden}
	exe := workertools.GateExecutable()
	servers := names(cfg["read_mcp_servers"])
	registered := []string{}
	if exe != "" {
		for _, name := range servers {
			if name != "--worker-tools" {
				registered = append(registered, name)
			}
		}
	}
	summary := object{"write": append(slices.Clone(open), "$TMPDIR"), "guarded": summaryGuard, "read": object{"web": true, "mcp": registered}, "network": grant, "packages": network["allowedDomains"], "publish": "refused", "secrets": "refused"}
	reach := append(slices.Clone(l.roots), l.dir, core.StateRoot())
	settings := object{"permissions": object{"allow": allow, "deny": deny, "ask": []string{"Bash", "Monitor"}}, "env": env, "sandbox": sandbox, "disableAllHooks": false}
	server := workertools.Server(l.dir, source, project, reach, settings, summary)
	if server != nil {
		servers = append([]string{"--worker-tools"}, servers...)
	}
	gates := []object{
		gate("mcp__.*", exe, "mcp-read-gate", servers),
		gate("Write|Edit|MultiEdit|NotebookEdit", exe, "worker-write-gate", append([]string{scratch()}, open...)),
	}
	settings["hooks"] = object{"PreToolUse": gates}
	if err := core.AtomicJSON(path, settings); err != nil {
		return nil, err
	}
	return server, l.summary(summary)
}
