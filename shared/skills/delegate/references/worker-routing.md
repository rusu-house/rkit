# Worker routing

Which model sits in which seat. The table is data in `shared/agents/worker-roles.json`
and is enforced by `rkit worker`; this file explains it.

## Machine-local selection, registry defaults

`harness.local.json` selects the coordinator (key `orchestrator`) and role-specific
workers. The dispatcher overlays agent/model/effort only; role
authority remains in this registry. Resolve before dispatching. A Codex-only environment
uses `["codex"]` for reviewer; a mixed environment may use `["codex", "claude"]`. The
following defaults apply only to roles not overridden locally. Saved runs keep their
routing across config changes.

In the mixed example, Opus 5.5 owns the goal, task split, integration and acceptance.
It may implement directly when it already has the context. For an isolated change
with an executable check, the configured implementer is Codex. To assign Claude Code
instead, use `--kind claude --model claude-opus-5-5 --effort high` on both
`worker resolve --role implementer` and the first dispatch. Prefer evidence
from similar changes over product stereotypes. Respect explicit user choices.

Check `rkit config` for `review_selection`. With `one-or-all`, use
`rkit review start --reviewer codex` or `--reviewer claude` for one
independent review. Prefer a fresh reviewer from the other product for bounded changes.
For higher-impact changes, uncertainty or a required pair, use `--full` to keep
everyone. Absent selection policy, keep all configured reviewers. A retry uses
the original seats. Never switch to get around a refusal or an adverse verdict.

## Profiles

| Profile | Routes to | Write | Use for |
|---|---|---|---|
| `plan` | claude / opus / xhigh | no | scoping underspecified work; the lane must ask, not assume |
| `integrate` | claude / opus / xhigh | no | merging worker reports and deciding acceptance |
| `investigate` | claude / opus / xhigh | no | bounded read-only forensics: a regression, a log, a diff |
| `implement` | claude / opus / high | yes | settled spec, produce the change |
| `migrate` | claude / opus / high | yes | terminal-heavy sequential chains where output feeds input |
| `review` | **pair**: claude/opus + codex/sol | no | two models, one diff |
| `monitor` | claude / haiku / no effort | no | bounded read-only diagnosis of failed CI jobs (the CI route) |
| `advise` | claude / fable / high | no | the advisor seat; never dispatched to a pane, reached with `rkit advisor ask` |

The table shows registry defaults. Start gated reviews through `review` so the
selected reviewers and their reports stay bound to the same diff.

`monitor` pins the lightweight model of each kind: claude/haiku, and codex/gpt-6.1-terra
when the kind is switched to codex (`model_by_kind`). It passes no effort, so the agent's
own default applies. The seat's job is bounded: the CI manager diagnoses the failed jobs
from the saved evidence and changes nothing.

## Permission scope follows the kind

The two agents express confinement differently, so the dispatcher writes each one's
boundary rather than trusting a prompt.

- **claude, every generated scope** — nothing inside the sandbox is refused by name. The dispatcher generates `<run-dir>/.role-settings.json` with
  Claude Code's `sandbox` on (`failIfUnavailable`, no unsandboxed retry), so every Bash
  call runs under Seatbelt (bubblewrap on Linux) and may run tests, linters,
  interpreters and any git verb. What the scope fixes is the boundary: where writes
  land, which secrets stay unreadable (`~/.ssh`, `~/.aws`, `~/.config/gh`, any `.env`,
  for the Read tool and Bash alike), and that `gh` and `git push` are denied. Reads are
  open everywhere else. Every worker can write its run's `artifacts/`, `$TMPDIR`, and a
  build cache outside the user's own (`GOCACHE` points there). `/tmp` and the per-user
  temp directory stay closed because programs outside the sandbox read them, so macOS
  `mktemp` needs a template under `$TMPDIR`. Localhost stays closed: opening it would
  also let the worker reach services listening on the host.
  Deleting files works in these workers and reaches only what the sandbox lets them
  write; the Bash guard stops it in every other Claude session.
- **claude, what crosses the boundary** — reading is open and sending stays closed.
  `WebSearch` and `WebFetch` are allowed on any site. Every MCP call is answered by a
  PreToolUse gate (`rkit mcp-read-gate`): it allows a call only when the server is
  listed in `read_mcp_servers` of `harness.local.json` by the name `/mcp` shows (no external
  servers by default) and the tool's name reads rather than writes, and refuses every other
  MCP call even when the user's own settings allow it. A gate that cannot run blocks the
  call too. So a reviewer can check what was agreed in Slack once
  that server is listed but cannot post there. Commands inside the sandbox lose the
  tokens in the environment, so a test that needs an API key does not run in a worker,
  and shell startup files and session transcripts are unreadable. To let a lane read
  another server, add it to `read_mcp_servers` before dispatching; the list is written
  into the run's `.role-settings.json`. When a worker reports that the gate refused a
  tool it needed, make the call yourself or register the server; do not add an allow
  rule, which the gate overrides.
- **claude, the editing tools** — `Write`, `Edit`, `MultiEdit` and `NotebookEdit` are not
  run in the sandbox, so a second PreToolUse gate (`rkit worker-write-gate`) holds
  them to the folders the sandbox writes: the worker's tree for a writer, the run's
  `artifacts/`, the caches and the session's own scratchpad.
  An `Edit` allow in the tree's `.claude/settings*.json` or in the user's settings no
  longer opens another folder to a worker. When a worker reports that the gate refused a
  path, give the lane that folder as its tree or make the edit yourself.
  A worker whose source tree pushes to github.com also gets the harness's own
  `gh_read` tool: pull requests, issues, CI runs and logs of that one repository, read
  through `gh` outside the sandbox.
  Bash `gh` stays refused, so writing to GitHub remains the coordinator's job.
  On a host with Docker the same server offers `container_run`: one command on a tar the
  worker packs under its `artifacts`, in a container the harness starts with no network
  and no host socket. Tests
  that open local ports run there. It starts only images already on the machine, so pull
  the image a lane needs before dispatching.
- **claude, writer** — writes its own tree. Edit/Write run outside the sandbox, so they are
  bounded by `Edit` allow rules over the same tree plus `dontAsk`. A worktree writer gets
  no rule over the checkout it came from. Its commands reach the package registries
  (crates.io, the Go proxy, npm, PyPI; `package_hosts` in `harness.local.json` replaces
  the list) and nothing else, and cargo, go, npm, pip and uv keep caches of their own, so
  a writer can add a dependency and build it. github.com stays
  closed, so a dependency fetched over git does not resolve.
- **claude, planner / investigator / integrator** — cannot write the tree they work in,
  the source repository, or external Git management directories of linked worktrees; the
  same paths are denied to Edit and Write. Bash has no outbound network. To run something
  that writes into the tree, the worker copies it under `$TMPDIR`.
- **claude, reviewer in a review copy** — writes its own copy, like the Codex half of the
  pair, but not the copy's `.git` or the source repository. Its build cache sits beside
  the copy, apart from the one writers use. Bash has no outbound network. It starts
  with `--setting-sources user`, so settings and MCP servers committed to the reviewed
  tree are not loaded, while the user's own MCP servers are. It is not started as the
  `code-reviewer` agent, whose tool list would keep MCP and the web from it; the
  dispatcher puts that agent's method in the brief instead.
- **claude, ci-manager** — uses its bundled settings in the run directory to inspect
  the PR and invoke the watcher. Its GitHub access is scoped to monitoring. It is not
  sandboxed, so git stays denied; the Read tool is opened for the repository only, so it
  can check a review finding against the code.
- **codex** — a permissions profile that extends Codex's `:read-only` or `:workspace`
  and denies the same secrets the Claude scope closes, plus
  `-a never` so a delegated worker never stalls on an approval nobody is watching, plus
  `--no-alt-screen` so its transcript stays in scrollback and can actually be read back.
  The CI watcher keeps `-s workspace-write`.

Be precise about how strong each of those is. Deny resolves before allow in Claude Code,
which means an exception cannot be carved out of a deny — a blanket `git *` deny once
cancelled every read-only git allow. Under `dontAsk` a call that would prompt is denied,
not asked, so a scope that allows too little fails one call at a time while the worker
keeps going; the dispatcher therefore refuses a settings file that is missing, is not
JSON, anchors a path rule at `/abs/...`, or gives a writer no `Edit`/`Write` allow rule,
before anything is reserved. Generated reader and writer settings mark Bash and Monitor as requiring approval. Claude
auto-allows sandboxed Bash, subject to the other permission rules. An excluded Bash
call needs approval, so `dontAsk` refuses it. Claude resolves sandbox exclusions and
pipelines itself. The same settings also allow Bash as a whole tool, because Claude sends some
sandboxed forms (a loop that uses its variable, `VAR=x cmd`, `eval`) to the rules instead of
auto-allowing them. The approval mark above is there so that the allow reaches sandboxed calls
only. CI monitoring uses
its own settings for the watcher and GitHub reads.

An explicit `--settings` is a Claude Code settings file, so the dispatcher refuses it for a
codex worker, before anything is reserved, instead of starting one that ignores it. For a
claude writer it replaces the generated scope wholesale, sandbox included. Pass one only
when you mean to own that boundary.

## Role tabs

Use `rkit` to start the configured coordinator and
`rkit resume <session-id>` to reopen its conversation.
Dispatch by role. Each new worker gets a tab in the coordinator's Space.
Send follow-ups to the existing worker. Set `AI_HARNESS_LAYOUT=roles` to share
tabs by role or `AI_HARNESS_LAYOUT=column` for the split layout.

`rkit layout task open` starts a separate task in a tab labelled
`orchestrator` in the same Space. `task check` compares its task ledger with
Herdr after restart.

## Legacy pane budget

`AI_HARNESS_WORKER_SLOTS` (default 3) is a **soft threshold, not a cap**, counted over the
coordinator's tab and its `workers` tabs. Below it a new pane is opened, so recently
finished workers stay available for follow-up questions. At or above it the dispatcher
recycles only completed slots with current explicit release authority, a persisted
report and unchanged full native identity. Old records without complete bindings
remain retained. If nothing qualifies it still opens a pane: work is never blocked on
housekeeping, and a `working` or `blocked` worker is never evicted. If the occupant will
not exit after two interrupts, the dispatcher leaves it alone.

Eligibility is checked against the pane's current occupant, not only the ledger record: a
pane a live run stands in is never a slot, and a pane whose displayed worker no longer
matches the terminal run that recorded it is skipped. Codex lanes with the adapter save
`report.md` through Stop. Saving a report (including `rkit review finish --from-pane`)
does not grant context release.

A recycled pane keeps the environment it was split with, so the dispatcher rewrites the
run bindings in the pane's shell before starting the next agent. Without that, lifecycle
hooks would file this worker's checkpoints under the previous run.

## Context release and same-conversation follow-up

Select the exact execution run, read its current `status.json`, then use:

```bash
rkit session release-context RUN_DIR \
  --expected-revision REV --expected-assignment ASSIGNMENT --reason 'All work integrated'
rkit session release-context RUN_DIR \
  --expected-revision REV --expected-assignment ASSIGNMENT \
  --pr-url https://github.com/OWNER/REPO/pull/NUMBER
rkit worker follow-up RUN_DIR \
  --expected-revision REV --expected-assignment ASSIGNMENT --brief 'Address review findings'
```

PR release checks that exact URL with a bounded `gh` call and accepts MERGED/CLOSED
only. OPEN, API errors or changed revision/identity preserve eligibility unchanged.
Release after merge is a coordinator action; no background watcher guarantees it.
Releasing does not close the pane. `rkit worker close RUN_DIR --reason ...`
closes it and records the reason as `worker.pane_closed`.
Explicit target run selection is the authority. Release children individually;
parent completion or one merged PR never releases a whole group. For multi-PR work,
verify the complete scope before granting a reason-based release.

Add `--wake` to notify an idle worker through its session transport. Codex
uses `codex queue --thread`. A new Claude Code worker launched with
`dispatch --kind claude --claude-channel` uses its local development Channel
after the interactive Claude Code confirmation. The notification carries the
message ID directly to the bound session, leaving
the pane's input buffer available to the user. The worker pulls and acknowledges
the request in that session. The dispatcher reports `wake.state=queued` for
the Codex queue and `wake.state=sent` when the Claude Channel has written the
notification. Both still require receipt from the worker. Workers without an
active transport keep the request available in the
inbox. For such a worker (a Claude Code worker started without
`--claude-channel`, which is every reviewer `review start` launches), add
`--pane-prompt` to type the same notification into its idle pane; the
dispatcher reports `wake.state=prompted`. Anything a person has drafted in
that pane's input is submitted with it, so use it on worker panes nobody is
typing in. A pending request can be signalled again when the worker is idle,
with or without `--pane-prompt`:

```bash
rkit worker wake-follow-up RUN_DIR --request-token TOKEN
```

Use `followup_request.token` from the queued request. The acknowledgement appears
as `followup_request.outcome=received`.

Follow-up uses a read-only Herdr lookup to confirm the named worker still matches the
recorded pane before it queues the request and archives the previous report under
`followups/<token>/`. The original bound session pulls and acknowledges the request
through the run inbox (`rkit inbox RUN_DIR pull`, then
`rkit inbox RUN_DIR ack --message MESSAGE_ID --token RECEIPT_TOKEN`).
Completed parents require `--reopen-parent` at queue time. Acknowledgement requires an
active parent when one exists. The worker retains its assignment and write scope while
the request awaits receipt.

## Pane layout (`AI_HARNESS_LAYOUT=column`)

With `column`, the dispatcher places every pane by the user's layout, so a coordinator, the PR hook, and a
resume all produce the same screen:

1. A tab keeps one main division. Alone, the coordinator is split to the right. Once it
   is split in two, the coordinator is never cut again: the other side is subdivided
   across the division, a right-hand column downward and a bottom row sideways. Side by
   side, a third pane cut the screen into three narrow columns, which the user found
   unreadable — and that happened even with an aspect-ratio rule, because a right-hand
   half is still wide in cells.
2. A tab holds `AI_HARNESS_TAB_PANES` panes (default 3, the coordinator included: one
   coordinator plus a column of two, exactly a review pair). When the coordinator's tab is
   full, the worker goes to a tab labelled `workers` in the same workspace that still has
   room, filled by the same rule from its top-left pane; failing that, a new `workers` tab
   is created.

Recycling (above) is tried first, among this coordinator's own finished workers. The
direction comes from the tab's root split as `herdr pane layout` reports it, not from
guessing with coordinates. Choosing a pane, recycled or new, holds one lock across all run
ledgers, because a `workers` tab is shared by every coordinator in the workspace. If a
new tab cannot be created, the worker goes into the coordinator's tab after all: a
crowded tab beats a lane that never starts.

`--split-pane` overrides this: that pane is split (`--split-direction`, default `right`,
with `--split-ratio` as the share the **split** pane keeps), and no slot is recycled.
With `--worktree`, Git prepares the checkout and the requested split opens in that directory.
Use it only when the user asks for a different arrangement.

## Startup screens

Workers start with update checks off — `DISABLE_AUTOUPDATER=1` in a claude pane, and
`-c check_for_update_on_startup=false` for codex — because a codex update prompt once took
the assignment's Enter as "update now", installed itself, and exited unread. The dispatcher
also waits for receipt before recording `assigned` (see durable-runs.md), so a screen that
still appears fails the dispatch with what it shows rather than passing silently.

## Reporting back

- claude workers: the Stop hook persists the final response as `report.md`, because the
  dispatcher injects `AI_HARNESS_RUN_DIR` into the pane and the assignment prompt binds
  the session that received it. Only that session reports; a session someone starts by
  hand in the same pane does not, and it gets CI monitoring for its own PRs as usual.
- codex workers with the adapter use the same Stop persistence. For legacy sessions, read the pane (`herdr agent read --source
  recent-unwrapped`), which is reliable because the worker runs inline rather than on
  the alternate screen. Persist anything worth keeping yourself.

## Overrides

`--kind`, `--model`, and `--effort` replace the routing decision. They never change the
lane's write authority — that is the caller's declared intent, not a model preference.
Override when you have a reason you can state; if the reason generalises, change the
registry and its tests instead of repeating the flag.
