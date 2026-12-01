# `hadron orca terminal` read probes and `context reset` (cli#1390): design as built

cli#1390 adds the screen-reading checks the team ran as host scripts on orca1,
as versioned contracts under `hadron orca terminal` beside `status`
([1187-orca-terminal-status.md](1187-orca-terminal-status.md)):

| command | contract | replaces on orca1 (retirement is the host manager's) |
|---|---|---|
| `input` | `terminal-input@1` | `worker-forensics`' composer read |
| `last-turn` | `terminal-last-turn@1` | the finished-turn stamp read by hand |
| `context` | `terminal-context@1` | `context-scan` (screen part only, see Limits) |
| `model-family` | `terminal-model-family@1` | `worker-models` (screen part only) |
| `context reset` | `terminal-context-reset@1` | typing a clear by hand (second PR) |

The work ships in two PRs, split by probe as the dispatch allows: **PR 1**
(hadron-cli#3461) the four read probes, **PR 2** `context reset` and the
`hadron orca` group help line that ruling R7 drops (the group no longer
promises it never types). Both are described here as built.

## Layers

| package | job |
|---|---|
| `internal/terminalprobe` | the four contracts and the closed `Reason` list. Pure; nothing Orca-specific, like `terminalstatus`. |
| `internal/orcaterm` (`probe.go`) | the screen readers: `ComposerText`, `LastTurnDuration`, `ContextLeft` (+ `ContextMeasure`), `ShownModel`, `ModelFamily`. Each answers only what the screen draws. |
| `internal/cmd/orca` (`probe.go`) | one resolver (`resolveProbe`) and one command builder (`probeSpec`) shared by the four commands. |

`status.go` gained two extractions, behaviour unchanged (its tests are
untouched and green): `resolveApp` (the App a name is looked up in) and
`readOwn` (read and classify a worker's terminals, agents over shells, more
than one agent terminal is ambiguous). The probes use both, so a probe and
`status` always agree on which terminal is a worker's.

## Decisions

- **Never types, by construction.** The probes' Orca client is
  `orcaterm.NewReadOnlyClient` (only `terminal list` and `terminal read` pass
  its guard). The behavioural pin is that the fake Orca records no other call
  on any screen; the client is defence in depth (its mutant is equivalent:
  no probe code path sends).
- **Unknown is typed, never a guess.** Every contract carries `reason`, null
  unless the probe answered unknown. The closed list: `no_agent`,
  `no_screen`, `bare_shell`, `multiple_terminals`, `unrecognized`,
  `rate_limited`, `menu_or_question`, `not_shown`. `not_shown` is the new one:
  a recognized screen that does not draw this fact now (no turn stamp, no
  context figure, the banner scrolled away).
- **The screen must draw the agent.** Orca's agent identity alone is not a
  recognized screen for a probe (`status` lets it stand in when a dialog hides
  the chrome; a probe reading a fact from that screen would be reading
  nothing). The one exception is a menu or question, a recognized screen of
  its own, which `input` reports as `menu`. When Orca and the screen name
  different agents, every probe answers `unrecognized`.
- **Strict probes.** `last-turn` and `context` also answer unknown on a
  usage-limit screen and on a menu or question, which cover the turn and the
  footer. `input` reports a menu as `menu` and a usage limit as unknown
  (`rate_limited`). `model-family` reads through both.
- **Unknown names are one answer.** A name that is no worker, a worker the App
  does not show, and a worker with no terminal on this host all exit 4 with
  one message that does not repeat the name (acceptance). `status` keeps its
  own answers (a known worker with no terminal is `dark/no_terminal`).
- **Orca first.** Each probe lists Orca before anything else, so off the host
  it exits 10 without a server read (as `status`).
- **Two context measures.** Codex draws "62% context left" (a share of the
  window); Claude Code draws "Context left until auto-compact: 7%" only when it
  is low. The figure is never printed without `measure`, and only the footer under
  the composer counts (below Claude Code's bottom rule, below Codex's `›`
  prompt line; cli#3465), so a transcript quoting a footer is not a figure,
  and a taller or shorter footer does not move the boundary. A screen with no
  composer has no footer to read: Claude Code's box is the last two rules
  with the `❯` prompt (`❯` then a space or nothing) opening it, the one
  boundary the composer parser reads too (`claudeBox`), so two transcript
  rules with no such prompt between them are no composer (cli#3465 blind F1
  and its delta). Limit: a transcript that draws the composer's whole shape
  (rule, `❯ ` line, rule) at column 0 cannot be told from the composer on
  screen text alone. Codex draws transcript prompts and menu options with `›`
  too, so its composer is the last `›` line only when every non-blank line
  under it is an indented footer-shaped line (`codexComposerLine`: the
  `codexFooterOnly` shapes, the context figure, or a notice from a closed
  glyph set; a transcript item starts at column 0, so a one-line reply
  quoting the whole footer is not footer); a hidden composer
  reads `not_shown` for both `context` and `model-family` (cli#3497). Orca
  blanks a draft's text in the tail, so a multi-line draft keeps the anchor.
- **Model and family.** `model` is the display name the screen draws (Codex's
  footer, effort word dropped; Claude Code's start banner, only until it
  scrolls away). A Codex screen is the `codex` family whatever its model. A
  Claude Code screen runs Claude, GLM and Kimi models, so its family comes only
  from a drawn model name (`ModelFamily`: opus/sonnet/haiku/fable/claude →
  claude, glm, kimi); a name on no list is `unrecognized`. Each word counts
  only as a whole word, at the start or after a non-letter and followed by
  the end or a non-letter, digits allowed (`glm5`, `claude-opus-5-5`); a name
  beginning `claude` is claude whatever other family word it holds (`Claude Kimi`
  is claude; cli#3465 blind F2). `Akimi 2` is on no list (cli#3465). Nothing is guessed
  from a worker's name, role or launcher profile.
- **Times as `status` prints them.** `checkedAt` UTC to the second;
  `endedAt` is `LastTurnAt` (time of day on screen, the latest such time not in
  the future, host zone) in UTC; `durationSeconds` reads the same stamp line,
  so both describe one turn.
- **Spec reach: NO.** These are host-local reads whose contracts are the
  CLI's (`agentic-usage`), consumed on one host; no other repo implements or
  checks them, as with `terminal-status@1`.

## Part 2: `context reset` (as built)

`hadron orca terminal context reset <worker|terminal-id> [--yes]`, a
subcommand of the `context` probe (`internal/cmd/orca/reset.go`), contract
`terminal-context-reset@1` (`result` sent · refused · send_failed, `command`,
`reason`). Ruling R7 (Holger, 2026-11-24): it stays in the orca group, and the
group pages drop their "never types" promise; they now name this command as
the one that types.

- **What it types.** The agent's own clear command: `/clear` (Claude Code),
  `/new` (Codex). No checkpoint is written; a worker resetting itself has
  `team session reset-context`, which checkpoints and relaunches.
- **When.** Only when the terminal is idle at an EMPTY prompt per `Classify`
  (no turn, nothing typed, no menu, dialog, question or usage limit), with the
  agent drawn by the screen itself (the probes' `unreadable(strict)` rule).
  Anything else is `refused` with exit 5, and nothing is sent.
- **Checked twice.** After the confirmation, a fresh `terminal list` must show
  the same handle with the same worktree and the same Orca `incarnationId` (a
  missing id cannot prove "the same process", so it refuses), and a fresh
  screen read must still pass the same rule and show the same agent. Only then
  does it send. This is the association `review:bind-terminal-evidence-to-target-process`
  asks for: the screen read and the send name the same Orca terminal, and the
  incarnation id ties it to one process across the two checks.
- **Orca client.** Delivery's guard (`orcaterm.Guard`: list, read, wait,
  send). Orca's send is the observed text+Enter send, retried only with Orca's
  own request id on an ambiguous transport failure (never re-typed).
- **Confirmation.** `cmdutil.Confirm`: asked on a terminal, otherwise `--yes`
  is required (exit 2 before anything is typed).
- **`sent` claims only the keystrokes.** Orca accepted the input; whether the
  agent cleared is not checked (a clear starts no turn Orca can observe).
- **`send_failed` claims nothing either way** (Gino's blind P2 at `2c1d4dd5`).
  The send is Orca's observed send, retried once with its request id after an
  ambiguous failure, and `Receipt` cannot tell "never typed" from "typed, not
  confirmed". So the receipt and the exit message say the keys may or may not
  have landed and to read the terminal before trying again; they never say
  nothing was typed.
- **Orca not answering at the second check** exits 10 with nothing typed and
  no receipt, as at the first; it is not reported as `terminal_changed`.
- Mutants: 14 run, 12 killed; the 2 survivors are equivalent (the delivery
  guard, as with the read probes; the clear-command lookup, since the screen
  rule admits only claude and codex). A failed re-list survived at `2c1d4dd5`
  because it refused `terminal_changed` like a missing handle; it now exits 10,
  and `TestResetSecondCheckOrcaFailures1390` kills the old behaviour.

## Follow-ups (cli#3465, as built)

The P3s deferred from #3461's reviews, with no change to any contract except
the named `family` answer above:

- **Context anchoring (F6).** `orcaterm.footer` returns the lines under the
  composer, newest first, instead of the last four non-blank lines.
- **Typed `probeSpec[T]` (F8).** `build` returns the contract type and `text`
  takes it, so a mismatched pair does not compile; no `any` and no type
  assertion. `reason()` folded into `status.go`'s now generic `reasonPtr`;
  `label` and `term` are `terminalLabel` and `terminalKey`.
- **Lazy binding reads (F9).** Both `resolveProbe` and `terminal status` read
  bindings through `bindings` (`status.go`): `of(t)` reads one terminal's,
  `all()` every terminal's, each at most once. A terminal id reads its own
  only. A name, `--all` and the App fallback read every terminal's. The fallback
  stays: `resolveApp` takes the reader and reads all bindings only when
  neither the terminal's binding, `--app` nor the App context names an App,
  so `terminal status <id>` with no App context still borrows the one App
  the other bindings name, or refuses several.

## Limits (stated, not hidden)

- `context` on Claude Code answers `not_shown` most of the time: the harness
  draws its figure only near auto-compaction. `context-scan` reads transcript
  files for exact token counts; that source is host-file-specific (per-account
  Claude config dirs) and out of this issue's screen-reading scope.
- `model-family` on a long-running Claude Code worker answers `not_shown`
  once the banner has scrolled away (`worker-models` reads transcripts).
- A draft's text is printed as the screen shows it (it may be what a person
  typed); text mode passes it through `output.SafeCell`.
- `context reset` leaves one window open: a draft typed by hand between the
  second screen read and the send would be submitted with the clear command
  in front of it. Orca's send has no idle-prompt check of its own, so the
  window is as short as the CLI can make it, not closed.

## Tests

- `internal/orcaterm/probe_1390_test.go`: each reader on recorded and
  synthetic screens, including the negative cases (a figure above the footer,
  the other family's stamp or figure, a quoted banner, a logo-like line with no
  title, over 100%).
- `internal/cmd/orca/probe_1390_test.go`: per-probe contract pins (exact key
  set and values, text line), typed unknowns, disagreeing families, off-host
  exit 10 with no server read, the three unknown-name cases as one answer, no
  call but list/read on any screen, terminal-id with no server read, multiple
  terminals.
