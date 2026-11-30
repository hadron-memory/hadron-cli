# Stop after an agent-ended session (hadron-cli#2980) — design as built

## Problem
`worker.end` stops a `stop_on_end: always` worker's agent (#2057 C2a), but the platform issues
`worker.end` only while the session is still open after the grace period. A worker that ends its own
session first was never stopped: in the #2058 pilot two workers sat idle at an empty prompt for 20+ minutes.

## Authority
- cor:agt:050:10: "Once the session has ended, by the worker or by end-session after the grace period, its
  host stops its process" (short-lived workers).
- Holger's ruling A, 2026-11-30 (chat #161948; issue comment 7281193162): the same authority for a
  long-lived worker whose host entry opts in with `stop_on_end: always`, under the four-part proof.
- Spec FIT (Victor, comment 7281295487): COMPLIANT with two conditions, both built: "task finished" is a fresh
  read of every assigned task; the stop is recorded only in the host's own log (cor:agt:070:03's set is closed).

## Where it runs
A step of the periodic relaunch sweep (`relaunch_loop.go`, Linux, typed `launch_via: orca`, APPLY), for each
desired row with no open session, before `relaunchRunner` (which still skips the row as `NO_OPEN_SESSION`,
so a stopped worker is never relaunched by the sweep). New code: `internal/hostpoller/stop_after_end.go`.

## The proof (all must hold; unknown is no)
1. **cwd**: a live agent this host launched for the worker, whose recorded worktree is the row's one
   worktree, serving a session this host recorded (`agentSessions`, set when the launch bound). The stop goes
   through `stopWorkerProcess`, which re-checks the session identity and the worktree binding (not another
   worker's, not another session, readable) under the binding lock at the signal.
2. **session ended**: a fresh targeted desired-state read (`RelaunchWorker`) shows the worker with no open
   session, the same worktree, and RUNNING/`LONG_LIVED` or STOPPED/`NO_OPEN_TASK`. Every other reason
   (leave-alone, paused, team-paused, halted, resetting, retired, sweep off, a short-lived worker holding a
   task) is skipped, in the first read and the fresh one.
3. **task finished**: `RelaunchDependencies.OpenTasks`, wired to `hostServer.OpenTasks`: one host-key
   `agentTasksPage(appRef, assignee: {worker}, status: [PENDING, STARTED], limit: 1)` read (total; the item is state-checked) (the App's own key may
   read without a session, #1755). A started task waiting on children is STARTED. An error, a null list or a
   row in another state is an error.
4. **tree clean**: `GitTree` on the worktree: a Git tree with no uncommitted changes (`TreeState` is injectable).

The worktree is reserved against a concurrent launch (`reserveWorktreeLaunch`) for the whole decision.

## Record
The host's own event stream only: `session-ended-stop` (worker, session, the proof, what was stopped) and
`session-ended-stop-skipped` (the reason, logged when the worker's session + reason pair changes). No platform record:
the S10 sweep line stays SKIPPED `NO_OPEN_SESSION`; no host-operation type is added.

## Follow-ups (hadron-cli#3449)
- A stop is logged on `stopWorkerProcess`'s own confirmation, not on the agent having been forgotten.
- **No pass deadline, candidates one at a time.** The pass runs in the relaunch job's goroutine; a check-in
  never waits for it and only one such job exists, so a slow pass delays later relaunch work, not the host's
  registration (cor:agt:070:01, the one constraint). Each step is bounded by itself; the clean-tree Git reads,
  which had no bound, get 30s, and every Git read on a worker's tree now waits at most 5s more for a process
  git left holding its output pipe (`gitWaitDelay`; a git that succeeded keeps its answer). While a candidate is judged its worktree stays reserved, so a launch for it is
  refused until the decision is made.
- `session-ended-stop` carries `reason` `SESSION_ENDED`. A failed fresh read keeps its scrubbed cause
  (`FRESH_READ_FAILED`); an answer about another App or host is `FRESH_READ_MISMATCH`.
- The desired-state values are constants from the generated enums (`internal/hostpoller/desired_state.go`).

## Limits
- An agent this host did not launch, or launched before a host restart, has no recorded session, so its end
  cannot be proven and it is never stopped this way (worker.end and a person still can).
- "Tree clean" is uncommitted changes only; unpushed commits do not block (stopping a process loses no commit).
- `worker.end`'s own stop is unchanged (out of scope).
