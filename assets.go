// Package assets holds the exact install manifest. Never embed a user's local overrides.
package assets

import (
	"embed"
	"encoding/json"
)

var ReleaseRepo string
var Version = version()

func version() string {
	data, err := Files.ReadFile(".claude-plugin/plugin.json")
	var plugin struct{ Version string }
	if err != nil || json.Unmarshal(data, &plugin) != nil || plugin.Version == "" {
		panic("invalid embedded plugin version")
	}
	return plugin.Version
}

//go:embed .claude-plugin/marketplace.json
//go:embed .claude-plugin/plugin.json
//go:embed claude/CLAUDE.local.md.example
//go:embed claude/CLAUDE.md
//go:embed claude/agents/ci-manager-settings.json
//go:embed claude/hooks/hooks.json
//go:embed claude/settings.json
//go:embed claude/workflows/onboarding.js
//go:embed claude/workflows/review-verify.js
//go:embed shared/AGENTS.md
//go:embed shared/agents/advisor-prompt.txt
//go:embed shared/agents/ci-manager.md
//go:embed shared/agents/code-reviewer.md
//go:embed shared/agents/skill-smith.md
//go:embed shared/agents/worker-roles.json
//go:embed shared/modes/autonomous.md
//go:embed shared/modes/interactive.md
//go:embed shared/rules/migrations.md
//go:embed shared/rules/security.md
//go:embed shared/skills/branch/SKILL.md
//go:embed shared/skills/code-review/SKILL.md
//go:embed shared/skills/code-review/references/first-review.md
//go:embed shared/skills/code-review/references/re-review.md
//go:embed shared/skills/code-review/references/independent-review.md
//go:embed shared/skills/consult/SKILL.md
//go:embed shared/skills/debug/SKILL.md
//go:embed shared/skills/delegate/SKILL.md
//go:embed shared/skills/delegate/references/durable-runs.md
//go:embed shared/skills/delegate/references/run-contract.md
//go:embed shared/skills/delegate/references/worker-routing.md
//go:embed shared/skills/docs/SKILL.md
//go:embed shared/skills/docs/assets/doc-page.html
//go:embed shared/skills/docs/references/research.md
//go:embed shared/skills/herdr/LICENSE
//go:embed shared/skills/herdr/NOTICE
//go:embed shared/skills/herdr/SKILL.md
//go:embed shared/skills/issue/SKILL.md
//go:embed shared/skills/pr/SKILL.md
//go:embed shared/skills/pr/references/explain.md
//go:embed shared/skills/pr/references/feedback.md
//go:embed shared/skills/pr/references/ready.md
//go:embed shared/skills/retro/SKILL.md
//go:embed shared/skills/skill-edit/SKILL.md
//go:embed shared/skills/skill-edit/references/propose.md
//go:embed shared/skills/spec/SKILL.md
//go:embed shared/skills/ui/SKILL.md
var Files embed.FS
