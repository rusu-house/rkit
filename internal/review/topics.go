package review

import "rkit/internal/args"

var ReviewCLI = args.Topic{Name: "review", Summary: "Assess changes and manage code reviews",
	Notes:   "Run start on a feature branch. Use its review directory for findings, dispose and rereview.",
	Example: "rkit review assess --base origin/main",
	Children: []args.Topic{
		{Name: "start", Summary: "Request review of committed changes",
			Values:   "--cwd --base --context --coordinator-pane --focus",
			Switches: "--full --playbook --herdr --native --external",
			Notes: `By default start runs the configured CLIs in independent copies (may incur charges).
--native is an alias for this default. Use --herdr for panes or --external for manual review.
Wait up to 30 minutes per CLI. Accepted reports complete only the individual reviews.
Inspect findings and finish the parent yourself. Rereview uses the same mode.
Use review retry PARENT for unanswered native requests.
The first configured reviewer reads ordinary changes. All reviewers read protected paths such as permissions,
credentials and releases, paths listed as protected in .rkit/review.json, and any change with --full.
With --external, give each reviewer its checkout and brief. Keep the report_header as the first line of its report.
Recover outstanding requests with review pending PARENT.
Import each report with review finish CHILD --file FILE --summary TEXT. Finish the parent after resolving findings.
With --focus supply one value per reviewer, comma-separated: read or run.
A branch gets three rounds. After that simplify, split or withdraw the change.`,
			Example: "rkit review start --base origin/main",
		},
		{Name: "retry", Summary: "Run only unanswered native review requests", Pos: "DIR", Example: `rkit review retry "$parent"`},
		{Name: "pending", Summary: "Show outstanding review requests without resending them", Pos: "DIR", Example: `rkit review pending "$parent"`},
		{Name: "assess", Summary: "Check whether a human review is needed",
			Values:  "--cwd --base",
			Notes:   "Exit 1 means a human review is required. Check the enforcement setting in the result.",
			Example: "rkit review assess --base origin/main",
		},
		{Name: "fingerprint", Summary: "Hash the working tree changes or verify a previous hash",
			Values:  "--cwd --expect",
			Example: "rkit review fingerprint --cwd .",
		},
		{Name: "findings", Summary: "Read findings from a review directory or a report", Pos: "[DIR]",
			Values:   "--report",
			Switches: "--markdown",
			Notes:    "Use DIR for a saved review, or --report FILE to parse a single report.",
			Example:  `rkit review findings "$dir" --markdown`,
		},
		{Name: "dispose", Summary: "Record how one or more findings were addressed", Pos: "DIR ID...",
			Values:  "--fixed --deferred --issue",
			Notes:   "Choose one disposition. Get IDs from rkit review findings DIR.",
			Example: `rkit review dispose "$dir" "$id" --fixed "$commit"`,
		},
		{Name: "rereview", Summary: "Request another review after addressing findings", Pos: "DIR",
			Values:  "--note",
			Notes:   "Asks only the reviewers whose findings or verdict are still open.",
			Example: `rkit review rereview "$dir" --note "Updated retry handling"`,
		},
		{Name: "finish", Summary: "Record a review result", Pos: "DIR",
			Values:   "--summary --file --unverified",
			Required: "--summary",
			Switches: "--from-pane",
			Notes:    "Use report.md in DIR, --file FILE or --from-pane. Specify at most one source.",
			Example:  `rkit review finish "$dir" --summary "Verified retry behavior"`,
		},
		{Name: "stats", Summary: "Summarize reviews in the repository",
			Values:  "--since --cwd",
			Example: "rkit review stats --since 2026-01-01",
		},
	}}
