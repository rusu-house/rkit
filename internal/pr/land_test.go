package pr

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCheckEnv(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("GH_TOKEN", "fixture")
	t.Setenv("CODEX_HOME", "/old")
	env, err := checkEnv(tmp)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(tmp, "codex-home")
	for _, pair := range []string{"TMPDIR=" + tmp, "CLAUDE_CODE_TMPDIR=" + tmp, "CODEX_HOME=" + home, "CARGO_NET_OFFLINE=true", "GIT_TERMINAL_PROMPT=0"} {
		if !slices.Contains(env, pair) {
			t.Errorf("missing %s", pair)
		}
	}
	if stat, err := os.Stat(home); err != nil || !stat.IsDir() {
		t.Errorf("missing isolated home: %v", err)
	}
	for _, pair := range env {
		if strings.HasPrefix(pair, "GH_TOKEN=") || pair == "CODEX_HOME=/old" {
			t.Error("inherited secret or agent state")
		}
	}
}

func TestSandboxSecrets(t *testing.T) {
	w := workspace{tree: "/work/tree", tmp: "/work/tmp"}
	settings := w.settings()
	deny := at(settings, "filesystem", "denyRead").([]string)
	want := strings.Fields(`
		~/.ssh/** ~/Library/Keychains/** ~/.aws/** ~/.gnupg/** ~/.kube/** ~/.azure/**
		~/.config/gcloud/** ~/.config/gh/** ~/.docker/config.json ~/.npmrc ~/.pypirc
		~/.netrc ~/.git-credentials ~/.claude/.credentials.json ~/.claude.json ~/.codex/**
		~/.cargo/credentials.toml ~/.config/github-copilot/** ~/.zsh_history ~/.bash_history
		~/.zsh_sessions/** ~/.zshrc ~/.zshenv ~/.zprofile ~/.zlogin ~/.bashrc ~/.bash_profile
		~/.profile ~/.pgpass ~/.my.cnf ~/.claude/projects/**/*.jsonl
		~/.claude/projects/**/tool-results/** ~/.claude/history.jsonl ~/.claude/paste-cache/**
		~/.claude/file-history/** ~/.claude/backups/** ~/.claude/sessions/** ~/.claude/daemon/**
		~/.claude/jobs/** ~/.claude/debug/** /**/.env /**/.env.* /**/.envrc ~/.npm/_logs
	`)
	if !slices.Equal(deny, want) {
		t.Errorf("denyRead: %q", deny)
	}
	if paths := at(settings, "filesystem", "allowWrite").([]string); !slices.Equal(paths, []string{w.tree, w.tmp}) {
		t.Errorf("allowWrite: %q", paths)
	}
}

func TestNormalizeDiff(t *testing.T) {
	const patch = "diff --git a/x b/x\nindex 12..34\n@@ -1 +1 @@\n line\r\n+new\n" +
		"diff --git a/y b/y\nindex 41..42\nBinary files a/y and b/y differ\n"
	for _, test := range []struct {
		from, to string
		same     bool
	}{
		{"12..34", "56..78", true},
		{"@@ -1 +1 @@", "@@ -3 +3 @@ somewhere", true},
		{"line\r", "line", false},
		{"+new", "+ new", false},
		{"41..42", "43..42", false},
	} {
		before := normalizeDiff([]byte(patch))
		after := normalizeDiff([]byte(strings.Replace(patch, test.from, test.to, 1)))
		if bytes.Equal(before, after) != test.same {
			t.Errorf("unexpected comparison for %q -> %q", test.from, test.to)
		}
	}
}
