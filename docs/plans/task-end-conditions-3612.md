# Task end conditions (cli#3612)

Design as built for hadron-cli#3612, adopting hadron-server#5971 (merge
`6434254d`, closes server#4856; Holger's ruling (a) of 2026-11-30 refining
cor:agt:050:08 and :02). The snapshot is refreshed to hadron-server
`83861eb5808395a749f7b1e6e67d76e097e19f12`. The MCP twin is hadron-server#6027
and out of scope (those tools are off since #3082).

## What changed

| Surface | Change |
|---|---|
| `team task create` | `--end-condition PR_FROZEN\|SEATS_STARTED`, repeatable, any case, sent as the enum. No flag omits the field (server default: none). No clear flag: a create has nothing to clear. |
| `team task update` | `--end-condition` (a list replaces) and `--clear-end-conditions` (sends `[]`). Neither leaves the field out (preserve). Both together: usage error, nothing sent. |
| `team task clone` | the same pair. Omitted keeps the source's (field absent); a list sets; `--clear-end-conditions` sends `[]` (sets none). |
| `team task get` | an `end conditions:` line (`none` when empty); `--json` carries `endConditions`, `[]` when empty. |
| `team task finish` | a `TASK_END_CONDITION_UNMET` refusal prints `cannot finish: end condition not met: <names>`, exits 5 (Conflict); the `--json` error `extensions` is `{code, conditions}`. |

## Wire semantics (the tri-state table)

| Command | no flag | `--end-condition X…` | `--clear-end-conditions` |
|---|---|---|---|
| create | key omitted | the list | n/a |
| update | key omitted (preserves) | the list (replaces) | `[]` (clears) |
| clone | key omitted (keeps the source's) | the list (sets) | `[]` (sets none) |

Create takes a typed `[]TaskEndCondition` with `omitempty`. Update and clone
take `json.RawMessage` (the tags precedent): a typed omitempty slice would drop
`[]`, and a clear must reach the server. Every operation that carries the input
type (`AgentTaskCreate`, `…CreateInstructed`, `IntakeClaimTask`,
`AgentTaskUpdate`, `…UpdateInstructed`, `AgentTaskClone`) states the same
annotation, because genqlient keeps one Go type per input.

## Decisions

- **The CLI refuses only what it can state exactly.** A repeated, blank or
  unknown `--end-condition` value, and a value with `--clear-end-conditions`,
  are usage errors before any call. The CLI does not check who may set them
  (the owner, whoever manages the App, a chain worker; an assignee alone gets
  `TASK_NOT_OWNER`, cor:agt:050:09): it sends and renders the refusal.
- **Help says what the server judges** (Victor's FIT on #3612): PR_FROZEN is
  "the task's PR has a frozen head"; SEATS_STARTED is "every scheduled review
  seat is started at the latest frozen head". Never "reviewed" or "approved":
  SEATS_STARTED holds with seats that are only STARTED. Cancel and hand-back
  are not gated, and the CLI gates neither.
- **`endConditions` is read in `AgentTaskGet` only**, beside `finishWithChild`,
  not in the shared `AgentTaskFields` fragment. Only `get` needs a server that
  has it, so every other task command keeps working against an older one. A
  validation refusal for either field falls down a ladder (review F1): first a
  document with `finishWithChild` only (a server that has the choice but not
  the conditions keeps the choice), then the legacy document with neither. Each
  unknown reads `unknown (older server)` / `null`; a server that has the field
  never gives null. Text names are sanitised with `output.SafeCell`; `--json`
  stays faithful. A refusal with no usable names still gets the fixed words
  `cannot finish: an end condition is not met`.
- **The refusal's conditions are fixed words.** `extensions.conditions` is read
  by `api.UnmetEndConditions`, which keeps only enum-shaped names, so free text
  or control characters from a proxy never reach a terminal or an agent. The
  server names no seat, slot, head or worker by design, and the CLI looks up and
  prints nothing more about why a condition fails.
- **Exit 5 (Conflict)** for `TASK_END_CONDITION_UNMET`: the task's state can
  change (freeze the head, start the seats), like `TASK_INVALID_TRANSITION`.

## Out of scope

The MCP tools (hadron-server#6027); a client-side owner check; any gate on cancel
or hand-back. A `--batch-file` task object is the generated create input, so it
carries `endConditions` through by its API name when the file names it (pinned);
the batch gets no flag spelling and no client-side check of the names.

## Tests

`internal/cmd/team_task_end_conditions_3612_test.go` (create, update, clone, the
refusals before any call, get text and JSON, the older-server get, the finish
refusal in text and JSON with its exit code, the help wording) and
`internal/api/task_end_condition_errors_3612_test.go` (the extension reader).
Red first on main, where the flags do not exist.
