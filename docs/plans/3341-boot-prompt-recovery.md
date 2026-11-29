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
   the relaunch stamp and the helper name it. Its Notes section says there is none. The prompt names it only when
   `--note-file` was given.
6. **Never "the newest".** Nothing the CLI prints sends a worker to its newest node. The hand-over half
   (`registerSessionCheckpoint` / `takeSessionCheckpoint`) waits for hadron-server#5532 and follows in its own PR.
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
- Item 6's hand-over after hadron-server#5532.

## Item 8: the chat step (follow-up PR)

Added to the issue after v0.63.0 (comment 7254600000). The chat step is now the agreed wording of
`base-agent-system:prompts:recover-after-context-reset` r4, step 5, verbatim: check that what the checkpoint says is
waiting still waits (read the message, thread or task it names), then read team chat the way the boot prompt says,
never cut the output, and mark read only what was actually read. It names no command. The old step
(`chat read --since <watermark> --all`, then `mark-read --through <head>`) is gone: a watermark can be tens of
thousands of messages back, and in the first live test three of three recovered workers cut that output and then
marked everything read. With no watermark to name, the shed no longer reads the chat cursor (`TeamDefaultChannel`,
`CheckChatCursor`); the #952/#1132 pins on that read were superseded by `TestSessionShedReadsNoChatCursor`.
