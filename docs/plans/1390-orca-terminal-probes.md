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

The work ships in two PRs, split by probe as the dispatch allows: **PR 1** the
four read probes (this document, as built), **PR 2** `context reset` and the
`hadron orca` group help line that ruling R7 drops (the group no longer
promises it never types). PR 2 extends this document when it lands.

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
  is low. The figure is never printed without `measure`, and only the footer's
  last four non-blank lines count, so a transcript quoting a footer is not a
  figure.
- **Model and family.** `model` is the display name the screen draws (Codex's
  footer, effort word dropped; Claude Code's start banner, only until it
  scrolls away). A Codex screen is the `codex` family whatever its model. A
  Claude Code screen runs Claude, GLM and Kimi models, so its family comes only
  from a drawn model name (`ModelFamily`: opus/sonnet/haiku/fable/claude →
  claude, glm, kimi); a name on no list is `unrecognized`. Nothing is guessed
  from a worker's name, role or launcher profile.
- **Times as `status` prints them.** `checkedAt` UTC to the second;
  `endedAt` is `LastTurnAt` (time of day on screen, the latest such time not in
  the future, host zone) in UTC; `durationSeconds` reads the same stamp line,
  so both describe one turn.
- **Spec reach: NO.** These are host-local reads whose contracts are the
  CLI's (`agentic-usage`), consumed on one host; no other repo implements or
  checks them, as with `terminal-status@1`.

## Limits (stated, not hidden)

- `context` on Claude Code answers `not_shown` most of the time: the harness
  draws its figure only near auto-compaction. `context-scan` reads transcript
  files for exact token counts; that source is host-file-specific (per-account
  Claude config dirs) and out of this issue's screen-reading scope.
- `model-family` on a long-running Claude Code worker answers `not_shown`
  once the banner has scrolled away (`worker-models` reads transcripts).
- A draft's text is printed as the screen shows it (it may be what a person
  typed); text mode passes it through `output.SafeCell`.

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
