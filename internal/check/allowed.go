package check

// Keep the exceptions tied to their original source snippets and reasons.
const agentCommand = "Public command names, flags, and dispatch sites"
const agentAsset = "Product assets"
const agentStored = "Agent names stored in run records"
const agentHook = "Product-specific hooks"
const agentGuard = "Host sandbox policy used by pre-bash-guard"
const agentExternal = "External name outside the adapter contract"
const envExternal = "Environment variable defined by an external tool or OS"
const envBeforeRule = "Variable named by its caller"

var envExceptions = []envException{
	{"CI", envExternal},
	{"CLAUDE_CODE_TMPDIR", envExternal},
	{"CLAUDE_CONFIG_DIR", envExternal},
	{"CODEX_HOME", envExternal},
	{"DOCKER_HOST", envExternal},
	{"GH_TOKEN", envExternal},
	{"GIT_DIR", envExternal},
	{"GIT_INDEX_FILE", envExternal},
	{"GIT_WORK_TREE", envExternal},
	{"GOMAXPROCS", envExternal},
	{"GOMODCACHE", envExternal},
	{"GOPATH", envExternal},
	{"HERDR_ENV", envExternal},
	{"HERDR_PANE_ID", envExternal},
	{"HERDR_SOCKET_PATH", envExternal},
	{"HERDR_WORKSPACE_ID", envExternal},
	{"HOME", envExternal},
	{"PATH", envExternal},
	{"PI_CODING_AGENT_DIR", envExternal},
	{"XDG_CONFIG_HOME", envExternal},
	{"XDG_DATA_HOME", envExternal},
	{"XDG_STATE_HOME", envExternal},
	{"CLAUDE_HOME", envBeforeRule},
	{"RANGE", envBeforeRule},
}

// Scope each exception to a file and spelling. The scan reports obsolete entries.
func agentExceptions() []agentException {
	var entries []agentException
	allow := func(path, why string, texts ...string) {
		for _, text := range texts {
			entries = append(entries, agentException{path + ".go", text, why})
		}
	}
	allow("assets", agentAsset, ".claude-plugin/", "claude/", "claude/CLAUDE.")
	allow("cmd/rkit/statusline", agentHook, `"claude"`)
	allow("internal/core/process_darwin", agentExternal, "procInfoCallListPIDs")
	allow("internal/agent/fixture", agentExternal, `Herdr: "pi"`)
	allow("internal/worker/policy", agentGuard, "CLAUDE_CODE_TMPDIR", "claude-%d", "PIP_CACHE_DIR")
	allow("internal/worker/secrets", agentExternal, "~/.claude", "~/.codex", "ANTHROPIC_API_KEY", "OPENAI_API_KEY")
	allow("internal/install/install", agentCommand, "--with-claude-plugin")
	allow("internal/dispatch/prompt", agentAsset, "claude/hooks")
	allow("internal/install/install", agentAsset, "claude/", ".claude-plugin/")
	allow("internal/hooks/guard_rules", agentExternal, "/tmp/claude-")
	allow("internal/hooks/signal_rules", agentExternal, "claude codex")
	allow("internal/pr/land", agentExternal, ".claude/skills/verify/")
	allow("internal/pr/land_check", agentExternal, "CLAUDE_CODE_TMPDIR", "@anthropic-ai/sandbox-runtime")
	allow("internal/review/docs", agentAsset, "claude.md", "claude.local.md")
	allow("internal/review/ledger", agentStored, `"claude"`, `"codex"`)
	allow("internal/review/runs", agentStored, `"claude"`, `"codex"`)
	allow("internal/workertools/host", agentExternal, ".claude", "CLAUDE_CONFIG_DIR", "/etc/claude-code", "Support/ClaudeCode")
	return entries
}
