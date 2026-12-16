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

func TestClaudeReviewCodexHome(t *testing.T) {
	dir := resolved(t.TempDir())
	t.Setenv("HOME", dir)
	run := filepath.Join(dir, "run")
	worker := object{"cwd": filepath.Join(run, "review-test", "checkout"), "private_review_copy": true}
	if _, err := WorkerArgs(object{"kind": "claude", "role": "reviewer"}, run, filepath.Join(dir, "source"), worker); err != nil {
		t.Fatal(err)
	}
	settings, err := core.Object(filepath.Join(run, ".role-settings.json"))
	home := filepath.Join(run, "review-test", "cache", "codex-home")
	if env, _ := settings["env"].(object); err != nil || env["CODEX_HOME"] != home || !isDir(home) {
		t.Fatal(settings["env"], err)
	}
}

func TestWorkerReviewIsolation(t *testing.T) {
	dir := resolved(t.TempDir())
	t.Setenv("HOME", dir)
	t.Setenv("CODEX_HOME", filepath.Join(dir, "codex"))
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
