# API 529 Overloaded screen, 2026-12-12 (cli#3750)

`resend-hint.json` is **reconstructed** from the first-hand evidence in cli#3750
and the finding `dev:findings:worker-idle-for-days-after-api-529`: the host poller
held four Claude Code workers as `held: draft` for days while the composer showed
a bare `❯` under a failed turn's `● API Error: 529 Overloaded` line, and the
terminal read carried `"draft": "Resend your message to try again"`, the harness's
dim placeholder after a failed turn, not text a person typed.

The tail follows the shape of the real 429 captures in `../usage-limit-3090`
(same Claude Code build, same rules and footer); only the error line differs. It
is not a byte capture of a 529 screen: a verbatim capture is owed if one is
recorded. `Resend your message to try again` is the full phrase here, where
Orca 1.4.247 reported only its cursor cell `R` (cli#3090). Under a 529 only the
whole phrase is lifted; `R` is held as a draft (cli#3751). Under a lifted usage
limit it is the reverse: only `R` is lifted. Each is pinned.
