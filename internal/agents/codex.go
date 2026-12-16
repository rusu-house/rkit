package agents

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"rkit/internal/adapter"
	"rkit/internal/config"
	"rkit/internal/core"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

func pinHome(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("Relative CODEX_HOME (%s). Set an absolute path to isolate worker files.", path)
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real, nil
	}
	return path, nil
}
func codexHome() (string, error) {
	if named := os.Getenv("CODEX_HOME"); named != "" {
		return named, nil
	}
	home := os.Getenv("HOME")
	const reason = "Cannot locate the Codex config directory (~/.codex): "
	if home == "" {
		return "", fmt.Errorf(reason + "HOME is unset. Set it to an absolute path.")
	}
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf(reason+"Invalid HOME (%s). Set an absolute path.", home)
	}
	return filepath.Join(home, ".codex"), nil
}
func codexArgs(route object) []string {
	var args []string
	ci := route["role"] == "ci-manager"
	if ci {
		args = append(args, "-s", "workspace-write")
	}
	args = append(args, "-a", "never", "--no-alt-screen", "-c", "check_for_update_on_startup=false", "-c", "features.apps=false", "--enable", "hooks")
	if ci {
		args = append(args, "-c", "sandbox_workspace_write.network_access=true", "-c", "sandbox_workspace_write.writable_roots=[]", "-c", "sandbox_workspace_write.exclude_slash_tmp=true", "-c", "sandbox_workspace_write.exclude_tmpdir_env_var=true")
	}
	if m := str(route["model"]); m != "" {
		args = append(args, "-m", m)
	}
	if e := str(route["effort"]); e != "" {
		args = append(args, "-c", "model_reasoning_effort="+e)
	}
	return args
}
func (l launch) codex() ([]string, error) {
	home, err := codexHome()
	if err != nil {
		return nil, err
	}
	args := codexArgs(l.role)
	if l.copy {
		return l.codexReview(args)
	}
	if l.role["role"] == "ci-manager" {
		return args, l.summary(nil)
	}
	home, err = pinHome(home)
	if err != nil {
		return nil, err
	}
	write, guarded := []string{}, l.roots
	base := ":read-only"
	access := l.codexAccess(home)
	if l.writer {
		base = ":workspace"
		tree := l.roots[0]
		write = []string{tree, "$TMPDIR"}
		guarded = []string{}
		var kept []string
		for _, name := range []string{".git", ".codex", ".agents"} {
			guarded = append(guarded, filepath.Join(tree, name))
			kept = append(kept, permission(name, "read"))
		}
		access = append(access, permissionRoots(kept))
	}
	secrets := "credentials"
	if macPolicy {
		secrets = "refused"
	}
	if err := l.summary(object{"write": write, "guarded": guarded, "network": "closed", "publish": "refused", "secrets": secrets}); err != nil {
		return nil, err
	}
	profile, err := writeProfile(home, base, access)
	if err != nil {
		return nil, err
	}
	args = append(args, "-p", profile, "-c", "default_permissions="+quoted(profile), "-c", "shell_environment_policy.ignore_default_excludes=false")
	var blank []string
	for _, name := range secretEnv() {
		upper := strings.ToUpper(name)
		if !strings.Contains(upper, "KEY") && !strings.Contains(upper, "SECRET") && !strings.Contains(upper, "TOKEN") {
			blank = append(blank, permission(name, ""))
		}
	}
	if len(blank) > 0 {
		args = append(args, "-c", "shell_environment_policy.set={ "+strings.Join(blank, ", ")+" }")
	}
	return args, nil
}

func permission(path, mode string) string { return quoted(path) + " = " + quoted(mode) }
func permissionRoots(kept []string) string {
	return quoted(":workspace_roots") + " = { " + strings.Join(kept, ", ") + " }"
}

func (l launch) codexAccess(home string) []string {
	var access []string
	for _, path := range privatePaths {
		access = append(access, permission(strings.TrimSuffix(path, "/"), "deny"))
	}
	// Linux Codex rejects a wildcard rooted at the filesystem root.
	roots := l.roots
	if macPolicy {
		roots = []string{""}
	}
	for _, name := range privateFiles {
		for _, tree := range roots {
			access = append(access, permission(tree+"/**/"+name, "deny"))
		}
	}
	if home == filepath.Join(os.Getenv("HOME"), ".codex") {
		home = "~/.codex"
	} else {
		access = append(access, permission(home, "deny"))
	}
	return append(access, permission(home+"/skills", "read"), permission(home+"/plugins/cache", "read"))
}

var generated = regexp.MustCompile("^rkit-worker-[0-9a-fA-F]{32}\\.config\\.toml$")

func pruneProfiles(home string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	running, err := exec.CommandContext(ctx, "ps", "-axww", "-o", "command=").Output()
	if err != nil {
		return
	}
	commands := string(running)
	files, _ := os.ReadDir(home)
	for _, f := range files {
		if !generated.MatchString(f.Name()) || strings.Contains(commands, strings.TrimSuffix(f.Name(), ".config.toml")) {
			continue
		}
		if info, err := f.Info(); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > 7*24*time.Hour {
			_ = os.Remove(filepath.Join(home, f.Name()))
		}
	}
}
func writeProfile(home, base string, access []string) (string, error) {
	pruneProfiles(home)
	id, err := core.UUID()
	if err != nil {
		return "", err
	}
	name := "rkit-worker-" + id
	text := fmt.Sprintf("[permissions.%s]\nextends = %s\n\n[permissions.%s.filesystem]\n%s\n", name, quoted(base), name, strings.Join(access, "\n"))
	return name, core.AtomicText(filepath.Join(home, name+".config.toml"), []byte(text))
}

func (l launch) codexReview(args []string) ([]string, error) {
	tree := l.roots[0]
	git := filepath.Join(tree, ".git")
	home := filepath.Join(filepath.Dir(tree), "home")
	if err := os.MkdirAll(home, 0777); err != nil {
		return nil, err
	}
	tmp := filepath.Join(os.TempDir(), "rkit-review-"+fmt.Sprintf("%x", sha256.Sum256([]byte(tree)))[:16])
	if err := os.Mkdir(tmp, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := os.Lstat(tmp)
	if err != nil {
		return nil, err
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || !info.IsDir() || info.Mode().Perm()&0077 != 0 || int(st.Uid) != os.Getuid() {
		return nil, fmt.Errorf("Temporary directory %s is not private", tmp)
	}
	if tmp, err = absolute(tmp); err != nil {
		return nil, err
	}
	if err := l.summary(object{"write": []string{tree, tmp}, "guarded": []string{git}, "network": "closed", "publish": "refused", "secrets": "readable"}); err != nil {
		return nil, err
	}
	access := []string{permission(":minimal", "read"), permission(l.dir, "read"), permission(tree, "write"), permission(git, "read"), permission(home, "write"), permission(tmp, "write")}
	skills, ok := os.LookupEnv("RKIT_SKILLS_DIR")
	if !ok {
		skills = filepath.Join(os.Getenv("HOME"), ".agents/skills")
	}
	if isDir(skills) {
		dir, err := absolute(skills)
		if err != nil {
			return nil, err
		}
		access = append(access, permission(dir, "read"))
	}
	if macPolicy {
		for _, path := range []string{"/Library/Developer/CommandLineTools", "/opt/homebrew/bin", "/opt/homebrew/opt", "/opt/homebrew/Cellar"} {
			if isDir(path) {
				access = append(access, permission(path, "read"))
			}
		}
	}
	for _, setting := range []string{
		"projects={ " + quoted(tree) + " = { trust_level = \"untrusted\" } }",
		"default_permissions=\"rkit-review-copy\"",
		"permissions.rkit-review-copy.filesystem={ " + strings.Join(access, ", ") + " }",
		"permissions.rkit-review-copy.network.enabled=false", "allow_login_shell=false",
		"shell_environment_policy.inherit=\"none\"",
		"shell_environment_policy.set={ HOME = " + quoted(home) + ", TMPDIR = " + quoted(tmp) + ", PATH = \"/opt/homebrew/bin:/Library/Developer/CommandLineTools/usr/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin\", GIT_CONFIG_GLOBAL = \"/dev/null\", GIT_CONFIG_NOSYSTEM = \"1\", OPENSSL_CONF = \"/dev/null\" }",
	} {
		args = append(args, "-c", setting)
	}
	return args, nil
}

func closeServers(args, roots []string) ([]string, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	open := names(cfg["read_mcp_servers"])
	if slices.Contains(open, "*") {
		return args, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, adapter.Lookup(adapter.Codex).Program, append(slices.Clone(args), "mcp", "list", "--json")...)
	for _, root := range roots {
		if isDir(root) {
			cmd.Dir = root
			break
		}
	}
	b, err := cmd.Output()
	value, decodeErr := core.DecodeJSON(b)
	servers, ok := value.([]any)
	if err == nil && (decodeErr != nil || !ok) {
		err = errors.New("unexpected output")
	}
	if err != nil {
		return nil, fmt.Errorf("Cannot list the Codex MCP servers to close them to the worker (%v). Run codex mcp list to see why.", err)
	}
	placeholders := map[string]string{"stdio": `command = "false"`, "streamable_http": `url = "http://127.0.0.1"`}
	var closed []string
	for _, item := range servers {
		server, _ := item.(object)
		name := str(server["name"])
		if slices.Contains(open, name) {
			continue
		}
		transport, _ := server["transport"].(object)
		placeholder, ok := placeholders[str(transport["type"])]
		if !ok {
			return nil, fmt.Errorf("Cannot close the Codex MCP server %s. Add it to read_mcp_servers or remove it.", quoted(name))
		}
		closed = append(closed, quoted(name)+" = { "+placeholder+", enabled = false }")
	}
	if len(closed) == 0 {
		return args, nil
	}
	return append(args, "-c", "mcp_servers={ "+strings.Join(closed, ", ")+" }"), nil
}

func init() {
	workers.Register(adapter.Codex, workerAdapter{
		usageEvent: "turn.completed",
		batch: func(a []string) []string {
			a = slices.DeleteFunc(a, func(s string) bool { return s == "--no-alt-screen" })
			// codex exec can request client approval despite the top-level
			// -a never. Pin the same policy in the batch configuration.
			return append(a, "-c", "approval_policy=never", "exec", "--ephemeral", "--json", "-")
		}, report: codexReport,
		permissions: func(l launch, _ string) ([]string, error) {
			args, err := l.codex()
			if err != nil {
				return nil, err
			}
			return closeServers(args, l.roots)
		},
		environment: func(_ bool) (map[string]string, error) {
			env := map[string]string{}
			if named := os.Getenv("CODEX_HOME"); named != "" {
				if _, err := pinHome(named); err != nil {
					return nil, err
				}
				if !utf8.ValidString(named) {
					return nil, errors.New("CODEX_HOME is not valid UTF-8")
				}
				env["CODEX_HOME"] = named
			}
			return env, nil
		},
	})
}

func codexReport(data []byte) string {
	var message string
	complete := false
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var e struct {
			Type string
			Item struct{ Type, Text string }
		}
		if json.Unmarshal([]byte(line), &e) != nil || complete {
			return ""
		}
		switch e.Type {
		case "error", "turn.failed":
			return ""
		case "item.completed":
			if e.Item.Type == "agent_message" {
				message = e.Item.Text
			}
		case "turn.completed":
			complete = true
		}
	}
	if !complete {
		return ""
	}
	return message
}
