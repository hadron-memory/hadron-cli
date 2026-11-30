# AGENT_HAS_NO_SYSTEM_MEMORY now uses exit 5

Unreleased (cli#3324, hadron-server#5142/#5110): the shared GraphQL error
mapper now classifies `AGENT_HAS_NO_SYSTEM_MEMORY` as Conflict (exit 5),
previously the unmapped generic Error (exit 1). The code fires when an
Agent's `system_memory_id` is NULL — a broken invariant, not a product
path — thrown by the server before any write by agent revision
group/list/create/publish/restore/delete, chat start and
`agent repair-system-memory`. The mapper is shared, so every command that
can hit the code moves at once; chat start needs no per-command change,
help or test of its own. Scripts matching exit 1 for that specific code
should handle exit 5 instead; the underlying state and message are
unchanged.

The code sits beside its `REVISION_PUBLISHED` / `REVISION_ONLY` siblings
(same Agent-state refusals, exit 5). The CLI names it in the revision
group's and each verb's help (revision_lock.go, revision_list_rm.go) and
in `agentic-usage.md`'s revision and repair clauses; the tests pin it in
`errors_test.go`'s mapper table, the `revision rm` refusal table
(agent_revision_list_rm_2533_test.go) and repair-system-memory's three
refusals with their exits (agent_lifecycle_58_test.go). No other code's
exit moved in this change.

**Minimum server version: 0.60.0** for `team grant actions` and
`team grant action` only (hadron-server#5412,
`GrantActionParameter.optional`): the query selects the field
unconditionally, and an older server refuses the field and fails the
whole GrantActions query — both commands error, with no degraded form.
Nothing else in this change needs a newer server: the exit-code move is
CLI-side (a code the server already sends), and the snapshot re-pin
changes no request any other command sends.
