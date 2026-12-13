package check

// Keep the exceptions tied to their original source snippets and reasons.
const agentCommand = "Public command names, flags, and dispatch sites"
const agentAsset = "Product assets and legacy migration paths"
const agentStored = "Stored keys and defaults required to read older runs"
const agentHook = "Product-specific hooks awaiting migration"
const agentGuard = "Host sandbox policy used by pre-bash-guard"
const agentExternal = "External name outside the adapter contract"
const envExternal = "Environment variable defined by an external tool or OS"
const envBeforeRule = "Legacy variable used by existing launch scripts"

var envExceptions = []envException{
	{"CI", envExternal},
	{"CLAUDE_CODE_TMPDIR", envExternal},
	{"CLAUDE_CONFIG_DIR", envExternal},
	{"CODEX_HOME", envExternal},
	{"DOCKER_HOST", envExternal},
	{"GH_HOST", envExternal},
	{"GH_REPO", envExternal},
	{"GH_TOKEN", envExternal},
	{"GIT_DIR", envExternal},
	{"GIT_INDEX_FILE", envExternal},
	{"GIT_WORK_TREE", envExternal},
	{"GOMODCACHE", envExternal},
	{"GOPATH", envExternal},
	{"HERDR_ENV", envExternal},
	{"HERDR_PANE_ID", envExternal},
	{"HERDR_SOCKET_PATH", envExternal},
	{"HERDR_WORKSPACE_ID", envExternal},
	{"HOME", envExternal},
	{"PATH", envExternal},
	{"XDG_CONFIG_HOME", envExternal},
	{"XDG_DATA_HOME", envExternal},
	{"XDG_STATE_HOME", envExternal},
	{"CLAUDE_HOME", envBeforeRule},
	{"RANGE", envBeforeRule},
}

// These are migration exceptions for names already present in the Go CLI.
// Scope each one to a file and spelling. The scan reports obsolete entries.
func agentExceptions() []agentException {
	var entries []agentException
	allow := func(path, why string, texts ...string) {
		for _, text := range texts {
			entries = append(entries, agentException{path + ".go", text, why})
		}
	}
	allow("assets", agentAsset, ".claude-plugin/", "claude/", "claude/CLAUDE.")
	allow("cmd/rkit/statusline", agentHook, `"claude"`)
	allow("internal/agents/policy", agentGuard, "CLAUDE_CODE_TMPDIR", "claude-%d")
	allow("internal/agents/secrets", agentExternal, "~/.claude", "~/.codex", "ANTHROPIC_API_KEY", "OPENAI_API_KEY")
	allow("internal/delivery/install", agentCommand, "--with-claude-plugin")
	allow("internal/delivery/install", agentStored, `"codex"`)
	allow("internal/dispatch/prompt", agentAsset, "claude/hooks")
	allow("internal/delivery/install", agentAsset, "claude/", ".claude-plugin/")
	allow("internal/delivery/retired", agentAsset, "claude/")
	allow("internal/hooks/signal_rules", agentExternal, "claude codex", "Another Claude session")
	allow("internal/pr/land_check", agentExternal, "CLAUDE_CODE_TMPDIR", "CODEX_HOME", "codex-home", "@anthropic-ai/sandbox-runtime")
	allow("internal/review/docs", agentAsset, "claude.md", "claude.local.md")
	allow("internal/review/ledger", agentStored, `"claude"`, `"codex"`)
	allow("internal/review/lookup", agentStored, `"claude"`, `"codex"`)
	allow("internal/worker/host", agentExternal, ".claude", "CLAUDE_CONFIG_DIR", "/etc/claude-code", "Support/ClaudeCode")
	return entries
}
