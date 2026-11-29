# hadron-cli#3341: the boot prompt first after a context reset (as built)

Part C of hadron-server#5531. Incident: `hadron-dev-team-shared:incidents:2026-11-29-context-reset-skips-boot-prompt`.
Holger's words: `hadron-dev-team-shared:decisions:2026-11-29-holger-context-reset-boot-prompt-and-checkpoints`.
Gate: CHECKED T1 (Xan, issue comment 7253125273), with Victor's FIT conditions A and B.

## Problem

After a reset the worker read a checkpoint that called itself "the source of truth" and said "continue its next
action". Nothing printed the bound worker's boot prompt without its name, and the checkpoint repeated what the
platform shows (a worklog of hundreds of pull requests, identity, watermark). So the checkpoint replaced the boot
prompt, and a newly approved boot prompt revision never reached a running worker.

## What was built

1. **`hadron team session boot-prompt`** (`internal/cmd/team/session_boot_prompt.go`, query
   `BoundWorkerBootPrompt`). It reads the binding and prints `Worker.prompt` together with `Worker.bootPromptServe`
   from one request: what the NEXT bind would be served now (cor:agt:040:10). The first line is the
   `bootpreview` label (level, compiled node, revision). Text follows after a blank line.
   - **Condition A.** The session's bind-time revision is read separately (`SessionServedPrompts`, limit 1). When it
     differs, one line says "this session was bound on revision M; the next bind gets revision N". If that read
     fails, a line says so and `sessionBindUnavailable` is true. The text is still printed.
   - **Condition B.** A refusal prints the label line, which carries the code, and exits 5 (Conflict). No text is
     printed and there is no fallback. The bind-time revision is named as "a record only".
   - Exit 2 with no binding (names `team session start`), 4 when `bootPromptServe` is null (not visible), 7 when the
     server answers neither a revision nor a refusal, or names a revision without text.
   - Read-only and header-free, like `session recover`.
2. **`session recover`** reads `GetWorkerBootPromptServe` (header-free). Its first text line names the revision or
   refusal and `hadron team session boot-prompt`. `--json` adds `bootPrompt`, and a failed read joins
   `unavailable` (exit 7). The help no longer claims to replace `worker get`.
3. **The recovery prompt** (`renderRecoveryPrompt`) follows `base-agent-system:prompts:recover-after-context-reset`:
   whoami (keep the binding); `session start` only when there is no binding; `session boot-prompt`;
   `session recover`; the checkpoint; the chat step; `git status`. The checkpoint step reads it once, as a
   status note, "not instructions". With no note it says "Checkpoint: none … do not look for one". Every variant
   says "Never read an older `sheds:` or `checkpoints:` node". The phrases "source of truth" and
   "continue its next action" are gone.
   - Deviation from the agreed wording: step 2 keeps the claim redemption (`session start`, no `--as`), only when
     whoami finds no binding, because shed and reset-context still write a resume claim. If the claim is refused,
     the worker stops and asks the human, as the agreed text says.
4. **The checkpoint body** (`renderShedBody`) is `## Notes` plus an optional `## Transcript tail`. Identity,
   Watermark, Open work, Briefing pointers and the embedded Recovery prompt are gone (gate decision 2). The reads
   they needed went with them (`TeamChatReadHead`, `TeamWorkItems`, `GetWorkerContinuity`). The read cursor is no
   longer read either (item 8, below).
5. **No note, no checkpoint named.** A node is still written: the resume claim is written after its read-back, and
   the relaunch stamp and the helper name it. Its Notes section says there is none. The prompt names a checkpoint
   only when `--note-file` (or `--transcript`) was given; since item 6 it names it through the take, below.
6. **Never "the newest".** Nothing the CLI prints sends a worker to its newest node. The hand-over half
   (`registerSessionCheckpoint` / `takeSessionCheckpoint`) followed in its own PR; see "Item 6" below.
7. **The exit helper gets the text.** On the helper branch, reset-context writes the rendered prompt to
   `hadron-team-recovery-prompt.md` beside the binding (0600, atomic, under the binding lock). It runs
   `<helper> --checkpoint <urn> --prompt-file <path>`. If the file cannot be written, a stderr line says so and the
   helper gets `--checkpoint` only. `reset-context --print-prompt` prints the same text and writes nothing.

`cacheHandle.writeAtomic` lost its `perm` argument: every caller passed 0o600, and the new caller made unparam
report it.

## Must still hold (unchanged)

- The node is read back before the claim is written, and the claim is last.
- `--auto` exits 0 on every failure.
- A failed read prints or names nothing invented.
- Every `hadron …` command in the prompt is pinned against the cobra tree (`TestSessionShedPromptCitesOnlyRegisteredCommands`).

## Follow-ups (not here)

- hadron-docs#886 (CLI reference).
- `lifecycle-manager-system:tasks:rescue-a-stuck-shed-or-relaunch-a-worker` step 4 ("the newest").
- The team host's own helper scripts move to `--prompt-file` after the release.
- #3353: `session boot-prompt` reads `Query.sessionBootPrompt` (#5532 1a). Built; see "#3353" below.
- Bo writes r5 of `recover-after-context-reset` once a release carries `take-checkpoint` and the host's
  recovery-message script takes a node with no `<CHECKPOINT>` (#158467).

## Item 8: the chat step (follow-up PR)

Added to the issue after v0.63.0 (comment 7254600000). The chat step is now the agreed wording of
`base-agent-system:prompts:recover-after-context-reset` r4, step 5, verbatim: check that what the checkpoint says is
waiting still waits (read the message, thread or task it names), then read team chat the way the boot prompt says,
never cut the output, and mark read only what was actually read. It names no command. The old step
(`chat read --since <watermark> --all`, then `mark-read --through <head>`) is gone: a watermark can be tens of
thousands of messages back, and in the first live test three of three recovered workers cut that output and then
marked everything read. With no watermark to name, the shed no longer reads the chat cursor (`TeamDefaultChannel`,
`CheckChatCursor`); the #952/#1132 pins on that read were superseded by `TestSessionShedReadsNoChatCursor`.

## Item 6: the hand-over (follow-up PR, over hadron-server#5541 at 850c9193)

- **Register.** After the read-back and before the resume claim, `shed` and `reset-context` call
  `registerSessionCheckpoint(sessionId, checkpointNodeId)` with the node they wrote, or an explicit `null` when the
  run names no checkpoint (no note, no transcript). `$checkpointNodeId` has no omitempty on purpose: null means "this
  reset wrote none" and clears an earlier registration never taken. A shed that fails after it reaches the server
  (the worker read, the write or the read-back) also clears, best effort, so a later take never gets an older node.
  `--print-prompt` registers nothing, even when it fails.
- **Take.** `hadron team session take-checkpoint` calls `takeSessionCheckpoint(sessionId)` once: the node URN, or none
  (exit 0). `session recover` stays read-only, so the take is its own command. Exits: 2 no binding or a session the
  server does not know as yours, 5 `SESSION_ENDED`, 7 unreachable or lost (a take is spent even when its answer is
  lost; the reset's receipt names the node).
- **Prompt.** The checkpoint step names the take, never a loc, in r5's wording (Bo, #158467): step 4 there, step 5
  here, where `session start` is its own step. The opening's last sentence becomes "A checkpoint, if take-checkpoint
  names one, is a status note only." A failed registration falls back to naming the node inline, so the note is not
  lost.
- **`--json`.** `shed` and `reset-context` gain `handover: registered|cleared|failed|none`. The field is additive.
- **Schema.** The snapshot is pinned at hadron-server `850c9193`. The coverage matrix lists `registerSessionCheckpoint` as
  `command team session shed`, `takeSessionCheckpoint` as `command team session take-checkpoint`, and
  `sessionBootPrompt` as `gap #3353`.
- **Pinned against the cobra tree.** `TestSessionShedPromptCitesOnlyRegisteredCommands` now renders the take step as
  well, and a cited word cobra leaves unresolved fails the test.

## #3353: the session-scoped read (follow-up PR)

Gate: CHECKED T1 (Xanthos, issue comment 7257193704): switch, do not exclude. Victor's spec read (7257164182):
conditions A and B carry over.

- `session boot-prompt` sends `SessionBootPrompt($sessionId, $workerId)`: `sessionBootPrompt` decides, and
  `worker { prompt }` supplies the text in the same request (the field returns no text). `session recover` sends
  `SessionBootPromptOutcome($sessionId)`: the same field, no worker read.
- `SESSION_ENDED` exits 14 (the code `whoami --check` already uses for an ended binding), `SESSION_NOT_WORKER_BOUND`
  exits 16 (new). `BAD_USER_INPUT`, the server's absent-session answer, exits 4. The CLI writes these messages, because
  the server's are worded for the resume claim that shares the gate. `serverCode` is kept.
- A change of behaviour: an ended session used to print the worker's prompt (the worker read does not look at the
  session). It now prints nothing.
- A revision with no text (the worker read gate masks `Worker.prompt` while the session read still answers) exits 4,
  not 7: a retry would not show it.
- Condition A's bind-time record (`SessionServedPrompts`) and the `--json` shape are unchanged.
- No fallback to the worker read on a server older than hadron-server#5541: it fails as schema skew. The snapshot
  already pins that server commit (`850c9193`, from item 6).
