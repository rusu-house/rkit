package agents

import (
	"os"
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/worker"
	"slices"
	"strings"
	"testing"
)

func TestWorkerSecrets(t *testing.T) {
	for _, name := range []string{"GITHUB_PAT", "myAccessToken", "PGPASSWORD", "AWS_SECRET_ACCESS_KEY", "service.credentials"} {
		if !sensitive(name) {
			t.Errorf("missed %s", name)
		}
	}
	for _, name := range []string{"TOKENIZERS_PARALLELISM", "MONKEY_PATCH", "PATH"} {
		if sensitive(name) {
			t.Errorf("overmatched %s", name)
		}
	}
	for _, path := range []string{"~/.codex/**", "~/.ssh/**", "~/.claude/projects/**/*.jsonl", "/**/.env.*"} {
		if !slices.Contains(SecretPaths(), path) {
			t.Error(path)
		}
	}
}
func TestClaudeCIWatcherCommands(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("RKIT_ROOT", "../..")
	role := object{"kind": "claude", "role": "ci-manager", "settings": "ci-manager-settings.json"}
	if _, err := WorkerArgs(role, dir, dir, object{"cwd": dir}); err != nil {
		t.Fatal(err)
	}
	settings, err := validateSettings(filepath.Join(dir, ".role-settings.json"), false)
	if err != nil {
		t.Fatal(err)
	}
	exe, err := watcher()
	if err != nil {
		t.Fatal(err)
	}
	allow := settings["permissions"].(object)["allow"].([]any)
	// Resumed assignments can still contain the original pr-watch instruction.
	for _, cmd := range []string{"pr watch", "pr threads", "pr-watch watch", "pr-watch threads"} {
		rule := "Bash(" + worker.Quote(exe) + " " + cmd + " *)"
		if !slices.Contains(allow, any(rule)) || slices.Contains(allow, any("Bash(*/rkit "+cmd+" *)")) {
			t.Errorf("expected %s pinned to the installed executable", cmd)
		}
	}
}

func fakeCodex(t *testing.T, body string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
}

func TestWorkerReviewIsolation(t *testing.T) {
	dir := resolved(t.TempDir())
	t.Setenv("HOME", dir)
	t.Setenv("CODEX_HOME", filepath.Join(dir, "codex"))
	fakeCodex(t, "echo '[]'\n")
	scratch := resolved(t.TempDir())
	t.Setenv("TMPDIR", scratch)
	repo := filepath.Join(dir, "source")
	run := filepath.Join(dir, "run")
	worker := object{"cwd": filepath.Join(run, "review-test", "checkout"), "private_review_copy": true}
	role := object{"kind": "claude", "role": "reviewer", "write": true}
	if _, err := WorkerArgs(role, run, repo, worker); err == nil {
		t.Fatal("accepted writer")
	}
	role["write"] = false
	role["settings"] = "unexpected.json"
	if _, err := WorkerArgs(role, run, repo, worker); err == nil {
		t.Fatal("accepted declared settings")
	}
	role["kind"] = "codex"
	args, err := WorkerArgs(role, run, repo, worker)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	if !slices.Contains(args, "permissions.rkit-review-copy.network.enabled=false") || !slices.Contains(args, `shell_environment_policy.inherit="none"`) || strings.Contains(joined, repo) || !strings.Contains(joined, `TMPDIR = "`+scratch+"/rkit-review-") {
		t.Fatal(args)
	}
	if again, err := WorkerArgs(role, run, repo, worker); err != nil || !slices.Equal(again, args) {
		t.Fatalf("relaunch changed the review environment: %v", err)
	}
	dirs, err := os.ReadDir(scratch)
	if err != nil || len(dirs) != 1 || !strings.HasPrefix(dirs[0].Name(), "rkit-review-") {
		t.Fatal(dirs, err)
	}
	if err := os.Chmod(filepath.Join(scratch, dirs[0].Name()), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := WorkerArgs(role, run, repo, worker); err == nil {
		t.Fatal("accepted a shared temporary directory")
	}
	worker["cwd"] = repo
	if _, err := WorkerArgs(role, run, repo, worker); err == nil {
		t.Fatal("review copy could use source")
	}
}
func TestCodexProfile(t *testing.T) {
	dir := resolved(t.TempDir())
	t.Setenv("HOME", dir)
	t.Setenv("CODEX_HOME", "relative")
	if _, err := PaneEnv("codex", false); err == nil {
		t.Fatal("relative home")
	}
	home := filepath.Join(dir, "custom")
	t.Setenv("CODEX_HOME", home)
	t.Setenv("EXAMPLE_PASSWORD", "hidden")
	fakeCodex(t, "echo '[]'\n")
	args, err := WorkerArgs(object{"kind": "codex", "write": true}, dir, dir, object{"cwd": dir})
	if err != nil {
		t.Fatal(err)
	}
	pos := slices.Index(args, "-p")
	if pos < 0 || !strings.Contains(strings.Join(args, " "), `"EXAMPLE_PASSWORD" = ""`) {
		t.Fatal(args)
	}
	data, err := os.ReadFile(filepath.Join(home, args[pos+1]+".config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range []string{permission(home, "deny"), permission(home+"/skills", "read"), permission(".git", "read"), permission("~/.ssh", "deny")} {
		if !strings.Contains(string(data), rule) {
			t.Errorf("missing %s", rule)
		}
	}
	s, err := core.Object(filepath.Join(dir, ".role-scope.json"))
	if err != nil || s["network"] != "closed" || s["publish"] != "refused" {
		t.Fatal(s, err)
	}
}

func TestCodexClosesServers(t *testing.T) {
	dir := resolved(t.TempDir())
	t.Setenv("HOME", dir)
	t.Setenv("CODEX_HOME", filepath.Join(dir, "codex"))
	cfg := filepath.Join(dir, "rkit.json")
	t.Setenv("RKIT_CONFIG", cfg)
	fakeCodex(t, `printf '%s\n' "$(pwd -P)" "$@" > "$HOME/listed"
test ! -e "$HOME/broken" || { echo 'token = "hidden-value"' >&2; exit 1; }
test ! -e "$HOME/odd" || { echo '[{"name":"odd","transport":{"type":"websocket"}}]'; exit 0; }
echo '[{"name":"slack","transport":{"type":"streamable_http"}},{"name":"docs","transport":{"type":"stdio"}},{"name":"a\"b","transport":{"type":"stdio"}}]'
`)
	launch := func(servers string) ([]string, error) {
		if err := os.WriteFile(cfg, []byte(`{"read_mcp_servers":`+servers+`}`), 0600); err != nil {
			t.Fatal(err)
		}
		return WorkerArgs(object{"kind": "codex", "write": false}, dir, dir, object{"cwd": dir})
	}
	args, err := launch(`["docs"]`)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(args, "features.apps=false") || args[len(args)-1] != `mcp_servers={ "slack" = { url = "http://127.0.0.1", enabled = false }, "a\"b" = { command = "false", enabled = false } }` {
		t.Fatal(args)
	}
	listed, err := os.ReadFile(filepath.Join(dir, "listed"))
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]string{dir}, args[:len(args)-2]...), "mcp", "list", "--json")
	if got := strings.Split(strings.TrimSuffix(string(listed), "\n"), "\n"); !slices.Contains(got, "-p") || !slices.Equal(got, want) {
		t.Fatalf("listed servers with %q, want %q", got, want)
	}
	if args, err := launch(`["*"]`); err != nil || strings.Contains(strings.Join(args, " "), "mcp_servers") {
		t.Fatal(args, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "odd"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := launch(`["docs"]`); err == nil || !strings.Contains(err.Error(), `"odd"`) {
		t.Fatalf("launched with a server it could not close: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "broken"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := launch(`["docs"]`); err == nil || strings.Contains(err.Error(), "hidden-value") {
		t.Fatalf("launched without closing the servers, or repeated the config: %v", err)
	}
}

func TestWorkerRejectsUnrelatedRkit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := core.InstalledBin(home)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if got := worker.GateExecutable(); got != "" {
		t.Fatalf("unexpected gate executable %q", got)
	}
	got, err := watcher()
	if err != nil || got != self {
		t.Fatalf("watcher: %q, %v", got, err)
	}
}
