# Agent ticker-subscription CLI (#3599), design as built

`agent ticker-subscriptions list|add|remove` (alias `ticker-subscription`) over
`agentTickerSubscriptions`, `addAgentTickerSubscription` and
`removeAgentTickerSubscription`. The contract is the issue body.

- **Output.** `list` is `[{id,name}]` in server order. A write is
  `{agentRef,name,changed,announcementFailed}`; the first two are the arguments
  as typed, with no read-back.
- **Worker session.** The writes send a bound worktree's session so the server
  refuses it (`cor:agt:080:35`); `list` sends none. They resolve through
  `Factory.ResolveImplicitWorkerSession`, the bound-if-present resolver with
  refusals that name no flag (these commands have none).
- **Binding checks.** Resolved before the `remove` prompt and re-verified just
  before the mutation. A worktree that was unbound and became bound in between
  is refused too. Off a TTY without `--yes`, nothing is read or sent.
- **Older server.** The ordinary schema-skew refusal; no fallback.
- **Spec reach.** No new citation: `cor:agt:080:02`, `:25`, `:35` cover it.
