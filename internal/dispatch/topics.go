package dispatch

import (
	"encoding/json"
	assets "rkit"
	"rkit/internal/agent"
	"rkit/internal/args"
	"rkit/internal/config"
	"rkit/internal/run"
	"slices"
	"strings"
)

// Help must work before setup and without a usable local config.
func registryChoices() string {
	data, err := assets.Files.ReadFile(config.Registry)
	var reg struct{ Roles, Profiles map[string]json.RawMessage }
	if err != nil || json.Unmarshal(data, &reg) != nil {
		return ""
	}
	list := func(entries map[string]json.RawMessage) string {
		var names []string
		for name := range entries {
			names = append(names, name)
		}
		slices.Sort(names)
		return strings.Join(names, ", ")
	}
	return "Roles: " + list(reg.Roles) + "\nProfiles: " + list(reg.Profiles) + "\nAgent kinds: " + strings.Join(agent.BuiltIn(), ", ")
}

var choices = registryChoices()

var Worker = args.Topic{Name: "worker", Summary: "Run agents directly or in Herdr",
	Notes:   "Use the directory printed by rkit session new as DIR. Use exec without Herdr, or start from a Herdr pane.",
	Example: `rkit worker resolve --role investigator`,
	Children: []args.Topic{
		{Name: "plan", Summary: "Estimate whether splitting independent work saves time (no execution)", Pos: "FILE",
			Notes: `Use - for stdin. JSON fields: startup_seconds (wait before an extra worker starts, while you keep working), merge_seconds (your own time per extra worker: briefing it and taking in its result), limit (1..8, default 3), tasks (id, seconds, after, resources).
Leave out startup_seconds or merge_seconds to use the median of your implementer, investigator, planner, integrator and migrator runs from the last 30 days: startup runs from the first dispatch until the worker has its assignment; merge is the time from creating the run to that dispatch plus the time from the worker's last finished report until the run is completed. Runs dated in the future and times that run backwards are left out. overhead_source says which values were given, measured or unknown. With fewer than 5 runs a value stays unknown, which keeps every task local.
Group work that depends on the same unresolved decision, even across different files. Use after for prerequisites and resources for exclusive write paths, servers or test pools. An explicit [] means no exclusive resources. Missing resources or work estimate keeps that task local.
Each wave ends when all its tasks and handoffs finish. With known durations and overhead, split the plan into stages only where all remaining tasks must wait for all earlier work. For each stage of up to 12 tasks, compare all legal waves and prefer fewer handoffs when estimates tie. Larger stages or plans with missing estimates use a longest-ready-first estimate.
The estimate cannot judge whether another agent has enough context or whether you can verify its result independently.
Estimates assume one coordinator can work alongside extra agents. Never grants permission, replaces review or starts a worker.`,
			Example: `echo '{"startup_seconds":12,"merge_seconds":8,"tasks":[{"id":"linux","seconds":90,"resources":["linux-runner"]},{"id":"mac","seconds":65,"resources":["mac-runner"]}]}' | rkit worker plan -`},
		{Name: "exec", Summary: "Run agents without Herdr and wait for reports", Pos: "DIR [DIR ...]",
			Values: "--role --kind --task-class --timeout --parallel --from", Required: "--role",
			Switches: "--retry",
			Notes: `Use investigator or implementer from the Git root where you created the sessions.
Each agent gets a separate copy of committed HEAD. Local edits are excluded.
Agents get their role brief and the task, not the worker guide Herdr workers
read (report format, PARTIAL handback), so state the report you need in the objective.
--parallel limits concurrent agents (default 1, max 8). --timeout is per CLI in seconds (default 900, max 7200).
--from DIR passes a successful report from the same repository and HEAD as context.
Use --kind to select an agent or --task-class for measured routing.
Monitor with worker wait DIR. Inspect report.md and the returned checkout, apply
wanted edits and run session verify in the original repository. A report never
completes a session. Repeat the same command to reuse intact reports for this
HEAD and retry unfinished investigations. Only temporary investigator failures
are retried automatically (once). Inspect unfinished implementation copies
before adding --retry to authorize a new attempt in a fresh copy. Old edits
are retained separately. Use a new session to request new work.`,
			Example: `dir=$(rkit session new "Trace a login failure")
rkit worker exec "$dir" --role investigator`},
		{Name: "start", Summary: "Start an agent in Herdr for an existing session", Pos: "DIR",
			Values:   dispatchOptions,
			Switches: channelFlag + " --run-coordinator",
			Required: "--role",
			Notes: choices + `

Run from a Herdr pane. DIR is the directory printed by rkit session new.
Preview the agent with rkit worker resolve --role ROLE.

Agent selection:
  --variant selects a result by index (default 0). Use --kind to switch agents.
  --task-class uses measured routing. Omit agent and model overrides.
  --brief replaces the default instructions for this assignment.

Workspace:
  --cwd sets the working directory. --worktree uses a separate Git checkout.
  --split-direction and --split-ratio (between 0 and 1) require --split-pane.
  --expected-revision prevents starting from stale session state.`,
			Example: `dir=$(rkit session new "Trace a login failure")
rkit worker start "$dir" --role investigator
rkit worker wait "$dir"`},
		{Name: "resolve", Summary: "Preview agent settings without starting an agent",
			Values:  "--role --profile --task-class --kind --model --effort",
			Notes:   "Specify --role or --profile. For measured routing use only --role and --task-class.\n" + choices,
			Example: "rkit worker resolve --role investigator",
		},
		{Name: "wait", Summary: "Wait for agent updates or reports", Pos: "[DIR ...]",
			Values:  "--timeout",
			Notes:   "Defaults to this conversation. After a restart, specify DIR. Timeout defaults to 540 seconds (maximum 3500).",
			Example: `rkit worker wait "$dir" --timeout 60`,
		},
		{Name: "guide", Summary: "Show the assignment and reporting instructions", Pos: "[DIR]",
			Notes:   "An assigned agent can omit DIR.",
			Example: `rkit worker guide "$dir"`,
		},
		{Name: "follow-up", Summary: "Send another task to the assigned agent", Pos: "DIR",
			Values:   "--brief --expected-revision --expected-assignment",
			Required: "--expected-revision --expected-assignment --brief",
			Switches: "--reopen-parent --wake --pane-prompt",
			Notes:    "Read revision and assignment ID with rkit session show DIR. --pane-prompt requires --wake.",
			Example:  `rkit worker follow-up "$dir" --expected-revision 3 --expected-assignment "$id" --brief "Check retries"`,
		},
		{Name: "wake-follow-up", Summary: "Wake an agent for a pending follow-up", Pos: "DIR",
			Values:   "--request-token",
			Required: "--request-token",
			Switches: "--pane-prompt",
			Example:  `rkit worker wake-follow-up "$dir" --request-token "$token"`,
		},
		{Name: "resend", Summary: "Retry delivery of the current assignment", Pos: "DIR",
			Values:  "--expected-assignment",
			Example: `rkit worker resend "$dir" --expected-assignment "$id"`,
		},
		{Name: "close", Summary: "Close the verified agent pane", Pos: "DIR",
			Values:   "--reason",
			Required: "--reason",
			Example:  `rkit worker close "$dir" --reason "Report accepted"`,
		},
		{Name: "reap", Summary: "Preview agent panes eligible for cleanup",
			Switches: "--apply",
			Notes:    "Only --apply closes eligible panes.",
			Example:  "rkit worker reap",
		},
	}}

var Layout = args.Topic{Name: "layout", Summary: "Manage Herdr tasks and pane bindings",
	Example: "rkit layout task list",
	Children: []args.Topic{
		{Name: "task", Summary: "Manage task workspaces",
			Example: "rkit layout task list",
			Children: []args.Topic{
				{Name: "open", Summary: "Open a task workspace in Herdr",
					Values:   "--task-id --objective --acceptance --cwd --agent --prompt " + run.TaskOptions,
					Required: "--task-id --objective",
					Notes:    run.TaskHelp + "\nUse up to 27 lowercase letters, digits and hyphens. Start with a letter or digit. The adhoc- prefix is reserved.",
					Example:  `rkit layout task open --task-id login --objective "Trace login failures"`,
				},
				{Name: "list", Summary: "List saved task workspaces",
					Example: "rkit layout task list",
				},
				{Name: "check", Summary: "Check one or all tasks in Herdr",
					Values:  "--task-id",
					Example: "rkit layout task check --task-id login",
				},
				{Name: "close", Summary: "Record completion or cancellation",
					Values:   "--task-id --summary",
					Required: "--task-id --summary",
					Switches: "--cancel",
					Example:  `rkit layout task close --task-id login --summary "Verified fix"`,
				},
			}},
		{Name: "session", Summary: "Manage the pane for a conversation",
			Example: `rkit layout session bind "$session_id"`,
			Children: []args.Topic{
				{Name: "bind", Summary: "Bind an agent conversation to this Herdr pane", Pos: "ID",
					Notes:   "Run in the intended pane with the agent conversation ID.",
					Example: `rkit layout session bind "$session_id"`,
				},
			}},
	}}
