# Billing B3: cost corrections (cli#3073), as built

Server: `correctUsageCosts` and the side-by-side cost reads (hadron-server#5024,
merged as hadron-server#5587) and the `CREDITS_EXHAUSTED` launch refusal
(hadron-server#5023). Plan:
`hrn:node:hadronmemory.com:hadron-server:design:subscription-billing-plan`,
section 8, slice B3. Rule consumed: `cor:dmo:170:06` (a correction is a separate
record; histories show the original and the correction side by side). No new
citation. Rulings 1–5 are the gate's, on the issue.

The committed schema snapshot (hadron-server `2d676711`) already carries every
field, so this change does not move `schema/SOURCE`.

## `billing correct-costs`

`--wrong`, `--corrected`, `--reason` required; `--batch <n>` sent as `limit`
only when given. One confirmation before the first call. Then the same input is
sent until `remaining` is 0.

| Outcome | Exit | Output |
|---|---|---|
| `remaining` reaches 0 | 0 | `{wrongPriceRowId, correctedPriceRowId, corrected, remaining, calls}` |
| first answer `{0, 0}` | 0 | the same object, plus a stderr note naming both no-selection cases |
| a call corrects nothing with units remaining | 1 | confirmed totals on stderr, no object |
| refusal or lost response | the error's | confirmed totals on stderr, no object, no retry |

The loop ends because the server selects only units whose current row is the
wrong one, so each corrected unit leaves the selection; the no-progress stop
covers an answer that breaks that. Re-running finishes an interrupted run.
There is no call cap: usage still being priced from a wrong row that is in
effect is more work, which the per-call stderr lines show; Ctrl-C ends the run.

Each call has the CLI's usual 30 second request timeout, while the server allows
a correction call longer. A call that outlasts it exits 7 like any lost answer,
though the server may apply it; the help says to re-run, with a smaller
`--batch` if it repeats.

Ruling 5: the server's answer carries only `corrected` and `remaining`, so the
CLI cannot tell "nothing used the row" from "only unselectable units did"; the
note names both.

## Corrections beside cost

| Command | `--json` key | Table | Null / zero |
|---|---|---|---|
| `billing spend` | `correctionMicroCents` (signed difference) | CORRECTION | `"0"` |
| `usage events` | `correctedCostMicroCents` | CORRECTED COST | null, `—` |
| `run` reads | `correctedCostMicroCents` | CORRECTED COST in `list`; `corrected cost` in detail only when set | null, `—` |

`costMicroCents` is unchanged everywhere.

## Deploy order

`spend`, `usage events` and every `run` command that returns a run now select
fields that exist only since hadron-server#5587. Against an older server they
fail document validation (nothing executes). Release the CLI only after the
server carrying #5587 is deployed. The issue's plan names this skew for `spend`
only; `usage events` and `run` take it too, through ruling 4. No second,
older-server operation is kept: the command fails loudly instead.
