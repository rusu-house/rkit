# Run contract

How `rkit session` stores a run, moves it between states and recovers it. The dispatcher and the lifecycle hooks enforce what follows, and the [dispatch procedure](durable-runs.md) says what the coordinator does. Read this page when the saved state of a run needs explaining or repairing.

## Contract

Default root (a relative `XDG_STATE_HOME` counts as unset):

```text
${RKIT_STATE_DIR:-${XDG_STATE_HOME:-~/.local/state}/rkit}/runs/
├── manual/session-*/           # `rkit session new "GOAL"`
├── tasks/
│   └── task-<task-id>/         # run opened by `rkit layout task open`
└── <owner>-<name>-<hash8>/     # repository ledger of the GitHub repository <owner>/<name>
    ├── <coordination-run-id>/  # optional workerless parent
    └── <execution-run-id>/     # one logical leaf and one active worker
        ├── run.json            # immutable intent and policy
        ├── status.json         # atomic current-state projection
        ├── events.jsonl        # append-only meaningful transitions
        ├── progress.md         # latest shared checkpoint
        ├── report.md           # concise human/agent handoff
        ├── .state.lock         # atomic state/update lock
        ├── .dispatch.lock      # permanent file used with flock; execution only
        ├── attempts/<n>/       # report.md / progress.md / outcome.json of each finished attempt
        ├── reports/            # earlier report.md contents the same worker replaced
        ├── followups/<token>/  # previous report/progress/status; same attempt and conversation
        └── artifacts/          # optional bounded logs or generated outputs
```

`<hash8>` is the first 8 hex digits of the SHA-256 of `<owner>/<name>`. `rkit post-pr-created` creates its runs in the repository ledger of the PR's repository, and `rkit review start` in the ledger of the GitHub repository the branch pushes to.

`run.json` contains `run_id`, `mode`, optional `parent_run_id`/`parent_run_dir`, `kind`, `objective`, `acceptance_criteria`, `cwd`, `coordinator`, `retry_policy`, `trigger`, and `created_at`. `status.json` contains `state`, `actor`, `attempt`, `summary`, `next_action`, `worker`, timestamps, lease fields, and a monotonic `revision`. Worker metadata includes `pane_id`, a deterministic `assignment_id`, and `dispatch_phase` (`reserved`, `pane-created`, `started`, `assigned`) so an interrupted assignment can be resent. `assigned` means the agent picked the assignment up — a claude worker's session bound to it, or a codex worker turned `working` — not merely that Herdr accepted the prompt; an unread assignment stays `started`, is re-delivered to an idle agent, restarts an agent that left its pane, and fails with the pane's last lines when the agent sits on a screen nobody predicted. A claude worker that only turned `working` has not picked it up: the prompt may have gone into a dialog. A failed delivery leaves the run `blocked` with the retry command in `next_action`; dispatching it again reuses the pane when it still exists, otherwise starts a new attempt, and moves the run back to `running` once the worker picks the assignment up. A session already bound to the assignment counts as picked up, so a late binding is never blocked or sent twice. `run_id` is the durable task identity; `pane_id` is only the currently bound execution handle and changes on replacement. `progress.md` carries the matching revision so a partial write is detectable; `status.json` remains authoritative.

Use two run modes only:

- `execution`: one logical leaf task, one active worker/lease, and zero or one coordination parent. A retry keeps the `run_id`, replaces the pane, increments `attempt`, and fences old pane reports with worker/assignment metadata. Incrementing `attempt` archives the ending attempt's `report.md`, a snapshot of `progress.md`, and an `outcome.json` under `attempts/<n>/`, and appends a summary to `status.attempts`; the dispatcher renders that history into the next brief so a replacement worker starts from what was observed and is told not to repeat the previous approach.
- `coordination`: no worker, pane, attempt, or lease. Its `status.children` is an automatically reconciled projection of direct execution children, including each child's state and active pane. A parent and its children are siblings in the same repository ledger. Nested coordination runs are intentionally rejected.

Create a coordination run only when the coordinator actually decomposes work into multiple independently supervised leaves. A single long task is one execution run; a simple task completed in the coordinator turn has no run. `rkit session init --mode coordination` creates a parent, and `init --mode execution --parent-run-dir <parent>` registers a child. `rkit session reconcile <run-dir>` repairs the projection after an interrupted update.

Use `rkit session` for create/update/heartbeat operations so `status.json` is replaced atomically and transitions are appended consistently.

Lifecycle hooks, not skill compliance, guarantee the baseline. They act only for the session the assignment prompt reached: UserPromptSubmit binds the session whose prompt starts with `[HERDR-WORKER]` and carries the recorded assignment ID (when Claude Code wraps the pasted prompt in a leading `<pasted_content …>` block, both are checked inside that block only), and every later event from any other session is ignored. The pane environment is not identity — a `claude` started by hand in a worker pane inherits it, and must neither claim the run nor overwrite `report.md` (a run with no recorded assignment was never dispatched and keeps trusting the environment). When `/clear`, `--resume` or compaction continues the bound worker under a new session ID, SessionStart moves the binding — only for those sources, only in the pane the run records, and only once a session already held this assignment; a fresh `startup` or a `fork` never takes it. Binding creates the start checkpoint, tool start/completion/failure refreshes heartbeat, AskUserQuestion records a blocker and wakes the coordinator, and Pre/PostCompact records the boundary and reload reminder. Binding also prints the worker guide (how to reach the coordinator and the advisor, where the worker may write, what to do when stuck, the report format); `rkit worker guide RUN_DIR` shows the same text. Stop persists the bounded final response as `report.md`; an unresolved exit becomes `blocked` and wakes the coordinator, while a missing report is rejected once before a fallback report is recorded. Stop also reads the first line of the report (`DONE`, `PARTIAL`, `BLOCKED`) into `status.outcome`: the state stays `blocked`, and `outcome` tells a finished report awaiting acceptance (`done`, listed as `reported`) from real trouble. A report with no first-line outcome, or a `PARTIAL`/`BLOCKED` one without `Tried:` and `Options:` lines, is sent back once per assignment, and no stop is rejected twice in a row (the missing-report rejection counts too); a run that was already `blocked` gets its `outcome` too and keeps its earlier reason only when the report states no ending, any transition other than Stop drops `outcome`, and `ci-manager` is exempt. Known routes use structured output: for example, the CI route's foreground `rkit pr watch <pr-url>` call maps its event to state (`settled` -> completed, `timeout` -> waiting, CI failure / unreplied review threads / no CI / closed PR -> blocked) without treating background startup or a weakened invocation as success; a raw `gh pr checks` poll can report pending or failure but never completes the run. A workflow may call `rkit session checkpoint` for semantic phase boundaries it knows explicitly; never ask the model to infer a generic phase boundary from every command.

## Lifecycle

```text
queued -> running -> completed
                  -> waiting -> running
                  -> blocked -> running
                  -> failed | cancelled
```

Only `completed`, `failed`, and `cancelled` are terminal. A passed test oracle or another explicit acceptance criterion is required for `completed`. `blocked` records a decision/input/permission dependency and an actionable `next_action`; it is not a synonym for difficulty.

Completion retains the worker conversation. Reclaim requires
explicit current coordinator `context_release` authority. Use `rkit worker
follow-up` for a completed/blocked/waiting run's same live worker: it archives prior
evidence, invalidates release, reopens ownership and requires a fresh same-session
inbox acknowledgement before old Stop/tool hooks can act. Accepted receipt permits
later controlled compaction/resume. Completed parents require `--reopen-parent` and
saved acceptance evidence; failed/cancelled parents refuse. Pending/uncertain
follow-ups cannot be automatically resent, replaced, reopened by a PR push or
restarted by CI resume. Inspect that existing conversation instead. Exact CLI and
release-after-merge procedure: [worker-routing.md](worker-routing.md#context-release-and-same-conversation-follow-up).

Child transitions are projected into the coordination parent after the child lock is released. Any blocked/failed/cancelled child blocks the parent; active children keep it running. A blocked child whose report says `DONE` counts as `reported`, not as a blocker: once every child is completed or reported, the parent becomes `waiting` and asks the coordinator to accept each report first. When every child is completed, the parent becomes `waiting`: the coordinator must integrate reports, run the parent acceptance oracle, and explicitly checkpoint the parent as completed. A coordination parent can never be assigned a worker or completed while a child is incomplete.

The current execution owner refreshes its lease before long operations. Lifecycle hooks compare the recorded worker name, pane ID when available, assignment ID when available, and attempt inside the same state lock as the update; an old pane cannot overwrite the current attempt's state or final report. An expired lease means `stale`: the coordinator first inspects the pane/process and evidence, then replaces the owner, which increments `lease_generation`. The route reconciler may replace a live lease early only when Herdr definitively reports the recorded worker absent; a control-plane error is `unknown`, not absence. Dispatch uses a permanent file with OS `flock` plus an expected status revision, avoiding both duplicate startup and stale lock deletion races. Increment `attempt` only when responsibility is (re)assigned, and stop automatic retries at `retry_policy.max_attempts`.

## Recovery and escalation

New conversations skip recovery. Resuming a conversation checks github-pr-* entries and skips recovery for a different recorded owner. Upstream PRs outside the origin ledger also require a matching nonempty session ID and Git common directory. Resume the owner after a crash. For a handoff or investigation, use `rkit session` to read saved state without triggering recovery. It shows recent local details and counts for older or unrelated runs. Only `rkit session restore` requests manual recovery. It never launches a worker for a coordination run. For the supported `github-ci` execution route only, it also restarts a queued/stale run when the recorded worker is absent and retries remain. It does so only for runs of the session's repository (same Git common directory or repository ledger key), and only after `gh pr view` reports the PR `OPEN`: a `MERGED` PR cancels the run, a `CLOSED` PR blocks it so a reopen and push can re-watch it, and an unreadable PR state skips the run without spending an attempt. Other kinds remain explicit until they gain a route-specific reconciler. Reconcile attention items in this order:

1. Read `run.json`, `status.json`, the event tail, and `report.md` if present.
2. Inspect the recorded worker through Herdr. A missing/unknown pane is an observation, not proof of failure.
3. If the lease is valid, leave ownership alone unless Herdr confirms its worker is absent. If stale or confirmed lost, record the reason and resume/replace within the retry limit. Do not automatically resume `blocked` work.
4. Escalate to the coordinator for intent that is ambiguous in a way that would be costly to redo if misread, permissions, destructive/external actions, exhausted retries, or a failed acceptance criterion. The inbox retains the message and references its durable evidence.

The coordinator reads machine state first, then `progress.md` only for runs that need attention. Classify a bottleneck as: self-recoverable, reroutable to another role, requiring a coordinator decision, or requiring human intent/authority. Give the human a compact packet containing objective, verified progress, blocker evidence, attempted remedies, options, and the exact decision required.

## Concurrency boundary

Use one lease owner per run. Read-only operational workers should use the run directory as cwd and receive role-scoped `dontAsk` permissions; do not rely on a prompt to protect the repository. Code-writing workers still require separate git worktrees. A worker may affect only its own run and artifacts.

Do not add a database or queue while runs live on one machine and one lease owner is sufficient. Reconsider storage only when multi-host claiming, transactional cross-run updates, indexed operational queries, access control, or event volume makes the file contract measurably inadequate.

## First event trigger

`rkit post-pr-created` handles one concrete route: successful `PostToolUse(Bash)` output from `gh pr create` containing a PR URL. It creates an idempotent `github-ci` run and starts a native watcher. Read review notices in the coordinator inbox. On CI failure, the read-only CI manager reports the SHA, failed job, cause, evidence and next action. Decide whether to retry or assign the fix to the original implementation worker, starting a new one when the original is unavailable.
