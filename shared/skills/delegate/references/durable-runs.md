# Work sessions

`rkit session` manages saved work. The ledger calls each record a `run`. Its `run_id` stays fixed when the agent conversation (`session_id`) changes.

Use a run only when work is delegated, event-triggered, long-running, or must survive a lost process/context. Simple work stays in the coordinator turn.

This page is the procedure for dispatching and supervising workers. The dispatcher and the lifecycle hooks keep the run records. The [run contract](run-contract.md) describes those records, the states and leases, recovery after a crash and the PR route; read it when the saved state of a run needs explaining or repairing.

## Enter safely

1. If the prompt forbids delegation or starts with `[HERDR-WORKER]`, stop this workflow and perform only the assigned worker task. Never delegate recursively.
2. Herdr control requires `HERDR_ENV=1`. If absent, continue independent work and report any unmet requirement for isolation or review.
3. `rkit worker` runs the Herdr commands that dispatch, wait and close need. Before you run a Herdr command yourself, such as reading a pane or repairing a failed dispatch, read and follow [[herdr]]. Treat the installed binary and its help output as the syntax authority. Command names differ between Herdr versions; run `herdr agent` and `herdr pane` to print the current groups rather than copying examples.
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

For a single assignment, use `dir=$(rkit session new "GOAL" --acceptance "CHECK")` before assigning work to a pane. Use `rkit session init` for explicit IDs, coordination or custom routing. Use one execution run per worker; multiple leaves share a workerless coordination parent. The parent verifies the combined result. After verification, use `rkit session done "$dir" "RESULT" --expected-revision N`. To cancel, use `rkit session cancel "$dir" "REASON" --expected-revision N`. For reviews, use `rkit review finish`. For record creation, leases, replacement and recovery, use the [run contract](run-contract.md). On resume, reconcile the ledger with Herdr before reassigning work.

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
