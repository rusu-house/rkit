# Work sessions

`rkit session` manages saved work. The ledger calls each record a `run`. Its `run_id` stays fixed when the agent conversation (`session_id`) changes.

Use a run only when work is delegated, event-triggered, long-running, or must survive a lost process/context. Simple work stays in the coordinator turn.

## Contract

Default root (a relative `XDG_STATE_HOME` counts as unset):

```text
${AI_HARNESS_STATE_DIR:-${XDG_STATE_HOME:-~/.local/state}/ai-harness}/runs/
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

## Enter safely

1. If the prompt forbids delegation or starts with `[HERDR-WORKER]`, stop this workflow and perform only the assigned worker task. Never delegate recursively.
2. Herdr control requires `HERDR_ENV=1`. If absent, continue independent work and report any unmet requirement for isolation or review.
3. REQUIRED SUB-SKILL: read and follow [[herdr]] before issuing Herdr commands. Treat the installed binary and its help output as the syntax authority. Command names differ between Herdr versions; run `herdr agent` and `herdr pane` to print the current groups rather than copying examples.
4. If `herdr status` reports `restart_needed: yes` or a command returns `protocol_mismatch`, stop and tell the user the Herdr server must be restarted. Do not run `herdr server stop` yourself; it exits every pane process including this session.

## Keep Herdr commands inside the permission prefix

Herdr permissions are granted by command prefix in settings. Whatever the current grant is, keep every invocation in a form that prefix matching can see.

- Invoke each Herdr operation as a standalone command whose argument vector starts with the literal `herdr`. Do not wrap it in `bash -c` / `bash -lc`, chain it with other commands, or use shell variables, substitutions, redirections, or globs in that invocation. Those forms fall outside a `Bash(herdr:*)` prefix rule, so an otherwise-permitted command still raises a prompt.
- Resolve dynamic workspace, tab, and pane IDs with a separate Herdr read command, then pass the returned literal ID to the next standalone command.
- `herdr server stop`, session deletion, and closing any workspace, tab, or pane must never run unless the user explicitly requests that exact action. The one exception is a worker pane the dispatcher started: close it only through `rkit worker close`, never with `herdr pane close`.

## Resolve the assignment

Check the role's configured model and authority before the first dispatch.

```bash
rkit worker resolve --profile implement
```

Use the resolver for each new run and the saved routing for an existing run. Consult [worker routing](worker-routing.md) for overrides, layout or permission issues.

## Create the run

For a single assignment, use `dir=$(rkit session new "GOAL" --acceptance "CHECK")` before assigning work to a pane. Use `rkit session init` for explicit IDs, coordination or custom routing. Use one execution run per worker; multiple leaves share a workerless coordination parent. The parent verifies the combined result. After verification, use `rkit session done "$dir" "RESULT" --expected-revision N`. To cancel, use `rkit session cancel "$dir" "REASON" --expected-revision N`. For reviews, use `rkit review finish`. For record creation, leases, replacement and recovery, use the [run contract](#contract). On resume, reconcile the ledger with Herdr before reassigning work.

## Isolate writes

- Start each writer in its assigned repository or worktree so the repository's instructions apply. Read-only workers may share the current directory.
- One writer per working tree is enforced by the dispatcher, which refuses a second writer over a tree a live run already owns. Do not route around that refusal; resolve the ownership.
- Give concurrent writers separate worktrees and non-overlapping ownership. Pass `--worktree <path>` so the dispatcher creates and binds it.
- Preserve pre-existing changes. Never let a worker reset, clean, overwrite, or reformat unrelated work.
- Prefer one implementation worker plus a read-only reviewer when independent write scopes are unclear.

## Create worker contracts

Use the role brief by default. A custom `--brief` replaces it: state the worker’s objective, owned paths, permitted and excluded actions, and the evidence required for acceptance. Either way, settle two things at dispatch instead of at integration:

- **The completion condition.** Write it into the run's acceptance criteria with the observation that proves each one, so the worker checks what step 1 of [Integrate and validate](#integrate-and-validate) will check.
- **Who saves each file the work produces.** Every Claude worker can write to its run's `artifacts/`, and a writer also to its tree; a read-only Codex worker can write nowhere ([worker routing](worker-routing.md#profiles) says which profiles write). Ask for a file only where the worker can write. For a place it cannot, such as the repository from a read-only role, ask for the full text in the report and save it yourself. Every worker guide except the CI manager's tells the worker to return the text when it cannot save where the brief asks.

When someone needs the result by a certain time, say so in the brief. Otherwise leave time out: the worker guide shows how long the worker has held the assignment and that no deadline is set.

Put inputs where the worker can read them. A worker reporting a missing input needs that input restored before retrying. The dispatcher supplies the assignment ID, run paths and worker constraints; hooks persist checkpoints and the report.

## Run workers concurrently

1. Inspect the current Herdr layout and live agents.
2. Dispatch each lane with one command per execution run. It reserves the attempt, opens a pane with the run bindings in its environment, starts the routed agent under its role scope, labels the pane, and delivers the brief — under a `flock` claim, so an interrupted launch resumes instead of double-starting:

   ```bash
   rkit worker start <run-dir> --role investigator
   ```

   Start the configured review before a push with `rkit review start` (see [[code-review]]); the pre-push gate only counts reviews it created. For implementation, add `--cwd` for an existing tree or `--worktree <path>` to give a writer its own tree. Do not hand-roll the sequence with `herdr pane split` and `herdr agent start`; the ordering guarantees live in the dispatcher, not in your memory of them.

   Leave placement to the dispatcher. Workers go to the role tabs by default. See [worker-routing.md](worker-routing.md#role-tabs).
3. Dispatch every lane before waiting on any one of them, so all workers begin concurrently.
4. Then wait for all of them with one command and act on what it returns:

   ```bash
   rkit worker wait
   ```

   It watches every worker this conversation dispatched and returns as soon as one reports, blocks, fails, finishes or sends a message, with the message bodies and the next commands. Each event is returned once; work that still needs you stays under `open`. Pass run directories or a coordination parent to narrow it; a CI manager is watched only when named. Give the shell call a timeout of 600000 ms (the Bash tool's `timeout` in Claude Code, `timeout_ms` in Codex).
5. Repeat dispatch, wait, handle until `wait` returns `reason: "idle"` and you have resolved what it lists under `open`, or parked it on purpose. `reason: "timeout"` means workers are still running: run `wait` again. `reason: "no-runs"` means `wait` found nothing to watch, not that nothing is running: after `/clear` or a restart, pass the run directories or the parent run. Do not sit on one worker with `herdr agent wait` while others run: a report from a worker you are not watching goes unseen.

A Stop hook holds your turn once when workers you dispatched are still running or wait on you. Treat it as the cue to run `wait`, not as an error. If only the user can decide, say what is pending and what you recommend, then stop again.

## Fix a failed dispatch yourself

A worker that did not pick up its assignment is the coordinator's problem, not the user's. The dispatcher leaves the run `blocked` with the pane's last lines as the blocker and the retry command in `next_action`.

1. Read the reason and the pane: `herdr agent read <name> --source recent-unwrapped --lines 40`.
2. Fix the cause within the worker's existing authority: restore a missing input, let the dispatcher restart an agent that left its pane, or replace a pane that no longer holds the worker.
3. Run the same `worker start` command again. It delivers the same assignment to the pane if it is still there, and otherwise starts a new attempt in a new pane; an assignment the worker already read is not sent twice. Retry at most twice.
4. Hand it to the user only when the fix needs a permission, credential or decision you do not have. State the missing decision or permission. Include the retry command if the user needs to run it.

## Supervise actively

- Use Herdr state and recent unwrapped output to distinguish working, done, blocked, and unknown. `wait` lists running workers under `active` with `quiet_minutes` and Herdr's view of them; one that is quiet and not `working` needs a look.
- A watcher finds stalls while no agent is running: a start that never bound (`unbound`), a worker gone quiet (`silent`), a report or question nobody picked up (`unattended`, `unanswered`), a parent left unintegrated. `wait` returns each once as `stalled` with a next command, the parent's included; act on it instead of waiting again. `rkit session stats --days 7` shows how long reports and stalls sat.
- Reconcile Herdr's observed state with `status.json`. If they disagree, record the observation and resolve ownership before retrying.
- Treat an expired lease as stale, not failed. Inspect evidence, then resume the same worker or start a replacement within the recorded retry limit.
- Read `progress.md` for blocked/stale runs and classify the bottleneck from evidence: self-recoverable, reroutable, coordinator decision, or human-only decision. Escalate only the last category to the user.
- Read `status.outcome` before the prose. `done` means the worker reported and waits for you: check `report.md` against the acceptance criteria, then mark the run completed or send a follow-up. `partial` and `blocked` carry `Tried:` and `Options:` in the report; pick an option, reroute, or escalate. `unstated` means the worker never said how it ended. `complete: false` means the report still lacks those lines after one send-back.
- Inspect a blocked worker's question and context before replying. Never approve blindly.
- Workers may consult the advisor on their own ([[consult]]); that is not delegation. Read `<run>/advisor/*/exchange.md` when a report leans on that advice, and ask for advice when it could resolve a technical uncertainty. The user decides product trade-offs.
- Escalate before destructive changes, permission expansion, security-sensitive choices, deployments, or external mutations.
- Send a focused follow-up when a worker drifts or misses an acceptance criterion.
- If alternate-screen output is incomplete, use the collection fallback documented in [[herdr]].

## Integrate and validate

1. Check the returned evidence against the user’s completion condition and resolve conflicting findings against repository evidence. Accept an implementation report when every acceptance criterion has a command, the expected and actual result, the exit code and the commit it ran on, and the diff stays inside the owned paths. For a criterion reported as `not run`, run it yourself or send a follow-up. An investigation is done when every question has an answer with evidence, or a stated gap and what it does to the conclusion. The worker guide asks each role for this report shape at startup, so a custom `--brief` does not need to repeat it.
2. Inspect every worker diff before integration.
3. Integrate only changes within assigned ownership and requested scope.
4. Run proportionate checks or a read-only review after integration.
5. Send a targeted follow-up when validation reveals a specific defect instead of restarting broad work.

Synthesize results rather than concatenating worker responses. Do not push, open or merge a PR, deploy, publish, or modify external issue state unless explicitly requested.

Once a PR exists, the session that opened it owns it until it is ready to merge. The PR watcher and the CI manager only observe and report. Follow [[pr]] for what to do when they report.

## Close a worker pane

Worker panes close by their role's `lifecycle` in `shared/agents/worker-roles.json`:

- `timed` (investigator, planner, integrator, reviewer, ci-manager): the reaper closes the pane 30 minutes after the run completes with a report or is cancelled. A blocked run stays open. A completed reviewer stays while its review is open, for up to 24 hours after its last activity, so that `rereview` can still reach it; starting a new review of the same branch lets the old reviewers close.
- `pr` (implementer, migrator): the pane stays until its PR ends.

Once you have integrated a worker's report and need nothing more from that conversation, close it now instead of waiting:

```bash
rkit worker close RUN_DIR --reason 'Integrated the report'
```

`rkit worker reap` lists what the reaper would close and why the rest stay, and under `stalled` the runs the watcher found stuck. A follow-up, or talking to the worker in its pane, restarts the count.
