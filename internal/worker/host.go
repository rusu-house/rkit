package worker

import (
	"ai-harness/internal/core"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

type offer struct {
	repo, gh, docker, archives, cache string
}

var slug = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_.-]*/[a-zA-Z0-9_][a-zA-Z0-9_.-]*$")

func repository(source string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "remote", "get-url", "origin")
	cmd.Dir = source
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	for _, prefix := range []string{"https://github.com/", "git@github.com:", "ssh://git@github.com/"} {
		if repo, ok := strings.CutPrefix(strings.TrimSpace(string(out)), prefix); ok {
			repo = strings.TrimSuffix(strings.TrimRight(repo, "/"), ".git")
			if slug.MatchString(repo) {
				return repo
			}
		}
	}
	return ""
}

func home() string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir
	}
	return filepath.Join(os.Getenv("HOME"), ".claude")
}

func list(v any) []string {
	// Generated settings use []string. JSON files decode to []any.
	if values, ok := v.([]string); ok {
		return append([]string(nil), values...)
	}
	a, _ := v.([]any)
	var items []string
	for _, item := range a {
		if s, ok := item.(string); ok {
			items = append(items, s)
		}
	}
	return items
}

// Treat each glob as opening its whole parent. A single leading slash in
// an Edit rule can refer to the settings directory, so check both roots.
func opened(data object, beside string) []string {
	permissions := obj(data["permissions"])
	files := obj(obj(data["sandbox"])["filesystem"])
	paths := append(list(files["allowWrite"]), list(permissions["additionalDirectories"])...)
	for _, rule := range list(permissions["allow"]) {
		if strings.HasPrefix(rule, "Edit(") && strings.HasSuffix(rule, ")") {
			path := rule[5 : len(rule)-1]
			paths = append(paths, path)
			if strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//") {
				paths = append(paths, "."+path)
			}
		}
	}
	for i, path := range paths {
		if path == "~" || strings.HasPrefix(path, "~/") {
			path = os.Getenv("HOME") + path[1:]
		} else {
			for strings.HasPrefix(path, "./") {
				path = path[2:]
			}
			if !filepath.IsAbs(path) {
				path = beside + "/" + path
			}
		}
		var parts []string
		for _, part := range strings.Split(path, "/") {
			if strings.ContainsAny(part, "*?[{") {
				break
			}
			if part != "" && part != "." {
				parts = append(parts, part)
			}
		}
		paths[i] = strings.Join(parts, "/")
		if filepath.IsAbs(path) {
			paths[i] = "/" + paths[i]
		}
	}
	return paths
}

// Never block on a FIFO supplied by the checkout or accept partial settings.
func settings(path, beside string) ([]string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil
	}
	unread := fmt.Errorf("%s could not be read as settings", path)
	if err != nil {
		return nil, unread
	}
	defer f.Close()
	const limit = 1 << 20
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, unread
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return nil, unread
	}
	v, err := core.DecodeJSON(data)
	if err != nil {
		return nil, unread
	}
	return opened(obj(v), beside), nil
}

func projectSettings(tree string) ([]string, error) {
	var reach []string
	for dir := tree; ; dir = filepath.Dir(dir) {
		folder := filepath.Join(dir, ".claude")
		if folder != home() {
			for _, name := range []string{"settings.json", "settings.local.json"} {
				paths, err := settings(filepath.Join(folder, name), dir)
				if err != nil {
					return nil, err
				}
				reach = append(reach, paths...)
			}
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return reach, nil
}
func sharedSettings() ([]string, error) {
	reach, err := settings(filepath.Join(home(), "settings.json"), home())
	if err != nil {
		return nil, err
	}
	for _, dir := range []string{"/Library/Application Support/ClaudeCode", "/etc/claude-code"} {
		paths, err := settings(filepath.Join(dir, "managed-settings.json"), dir)
		if err != nil {
			return nil, err
		}
		reach = append(reach, paths...)
		more := filepath.Join(dir, "managed-settings.d")
		entries, err := os.ReadDir(more)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s could not be read as settings", more)
		}
		for _, entry := range entries {
			if filepath.Ext(entry.Name()) == ".json" {
				paths, err := settings(filepath.Join(more, entry.Name()), dir)
				if err != nil {
					return nil, err
				}
				reach = append(reach, paths...)
			}
		}
	}
	return reach, nil
}

func canonical(path string) string {
	if path == "" {
		return ""
	}
	if !filepath.IsAbs(path) {
		cwd, err := os.Getwd()
		if err != nil {
			return ""
		}
		path = cwd + "/" + path
	}
	real, _ := filepath.EvalSymlinks(path)
	return real
}
func outOfReach(path string, reach []string) string {
	real := canonical(path)
	if real == "" {
		return ""
	}
	inside := func(dir string) bool { return real == dir || strings.HasPrefix(real, strings.TrimRight(dir, "/")+"/") }
	for _, root := range append([]string{"/tmp", "/private/tmp", "/var/tmp", os.TempDir()}, reach...) {
		if inside(root) {
			return ""
		}
		if resolved := canonical(root); resolved != "" && inside(resolved) {
			return ""
		}
	}
	return real
}
func binary(name string, reach []string) string {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		exe := filepath.Join(dir, name)
		if f, err := os.Stat(exe); err == nil && f.Mode().IsRegular() {
			return outOfReach(exe, reach)
		}
	}
	return ""
}
func modules() string {
	if cache := os.Getenv("GOMODCACHE"); filepath.IsAbs(cache) {
		return cache
	}
	paths := filepath.SplitList(os.Getenv("GOPATH"))
	valid := len(paths) > 0 && filepath.IsAbs(paths[0])
	for _, p := range paths {
		if p != "" && !filepath.IsAbs(p) {
			valid = false
		}
	}
	if valid {
		return filepath.Join(paths[0], "pkg/mod")
	}
	if home := os.Getenv("HOME"); filepath.IsAbs(home) {
		return filepath.Join(home, "go/pkg/mod")
	}
	return ""
}

// GateExecutable refuses symlinks as well as builds in a worker's tree.
func GateExecutable() string {
	home := os.Getenv("HOME")
	if !filepath.IsAbs(home) {
		return ""
	}
	installed := core.InstalledBin(home)
	if core.IsRkit(installed) {
		return installed
	}
	return ""
}

// Server pins host tools before the worker starts. The tool server will
// recheck those paths against the project's settings at startup.
func Server(run, source, project string, reach []string, scope, summary object) object {
	shared, err := sharedSettings()
	if err != nil {
		summary["withheld"] = "gh_read and container_run: " + err.Error()
		return nil
	}
	archives := filepath.Join(run, "artifacts")
	_ = os.MkdirAll(archives, 0777)
	exe := GateExecutable()
	if exe == "" {
		return nil
	}
	reach = append(reach, opened(scope, "/")...)
	reach = append(reach, shared...)
	args := []string{"worker-tools"}
	if repo := repository(source); repo != "" {
		if gh := binary("gh", reach); gh != "" {
			args = append(args, "--repo", repo, "--gh", gh)
			obj(summary["read"])["github"] = repo
		}
	}
	docker := binary("docker", reach)
	if real := canonical(run); docker != "" && real != "" {
		args = append(args, "--docker", docker, "--archives", filepath.Join(real, "artifacts"))
		cache := outOfReach(modules(), reach)
		if info, e := os.Stat(cache); e == nil && info.IsDir() && !strings.Contains(cache, ",") {
			args = append(args, "--go-mod", cache)
		}
	}
	if len(args) == 1 {
		return nil
	}
	summary["containers"] = docker != ""
	if project != "" {
		args = append(args, "--project", project)
	}
	return object{"command": exe, "args": args}
}

func Quote(s string) string {
	if s != "" && !strings.ContainsAny(s, "\n\t |&;<>()$\x60\\\"'*?[#~=%") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
