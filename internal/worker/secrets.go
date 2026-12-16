package worker

import (
	"os"
	"slices"
	"strings"
	"unicode/utf8"
)

// A trailing slash marks a directory whose listing the adapter must also hide.
var privatePaths = []string{
	"~/.ssh/", "~/Library/Keychains/", "~/.aws/", "~/.gnupg/", "~/.kube/", "~/.azure/",
	"~/.config/gcloud/", "~/.config/gh/", "~/.docker/config.json", "~/.npmrc",
	"~/.pypirc", "~/.netrc", "~/.git-credentials", "~/.claude/.credentials.json",
	"~/.claude.json", "~/.codex/", "~/.cargo/credentials.toml", "~/.config/github-copilot/",
	"~/.zsh_history", "~/.bash_history", "~/.zsh_sessions/", "~/.zshrc", "~/.zshenv",
	"~/.zprofile", "~/.zlogin", "~/.bashrc", "~/.bash_profile", "~/.profile", "~/.pgpass",
	"~/.my.cnf", "~/.claude/projects/**/*.jsonl", "~/.claude/projects/**/tool-results/**",
	"~/.claude/history.jsonl", "~/.claude/paste-cache/", "~/.claude/file-history/",
	"~/.claude/backups/", "~/.claude/sessions/", "~/.claude/daemon/", "~/.claude/jobs/",
	"~/.claude/debug/",
}

var privateFiles = []string{".env", ".env.*", ".envrc"}

// SecretPaths returns the globs shared by worker and landing policies.
func SecretPaths() []string {
	paths := slices.Clone(privatePaths)
	for i, path := range paths {
		if strings.HasSuffix(path, "/") {
			paths[i] += "**"
		}
	}
	for _, name := range privateFiles {
		paths = append(paths, "/**/"+name)
	}
	return paths
}

func sensitive(name string) bool {
	var spaced strings.Builder
	lower := false
	for _, c := range name {
		if lower && c >= 'A' && c <= 'Z' {
			spaced.WriteByte('_')
		}
		lower = c >= 'a' && c <= 'z'
		if lower {
			c -= 'a' - 'A'
		}
		spaced.WriteRune(c)
	}
	for _, part := range strings.FieldsFunc(spaced.String(), func(c rune) bool { return !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') }) {
		if part == "KEY" || part == "PAT" {
			return true
		}
		for _, end := range []string{"TOKEN", "TOKENS", "SECRET", "SECRETS", "PASSWORD", "PASSWD", "CREDENTIAL", "CREDENTIALS", "APIKEY"} {
			if strings.HasSuffix(part, end) {
				return true
			}
		}
	}
	return false
}

func secretEnv() []string {
	names := []string{"ANTHROPIC_API_KEY", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "GH_TOKEN", "GITHUB_TOKEN", "GITLAB_TOKEN", "HF_TOKEN", "NPM_TOKEN", "OPENAI_API_KEY"}
	for _, pair := range os.Environ() {
		name, _, _ := strings.Cut(pair, "=")
		if utf8.ValidString(name) && sensitive(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}
