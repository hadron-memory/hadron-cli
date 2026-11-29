# AGENT_HAS_NO_SYSTEM_MEMORY now uses exit 5

Unreleased (cli#3324, hadron-server#5142/#5110): the shared GraphQL error
mapper now classifies `AGENT_HAS_NO_SYSTEM_MEMORY` as Conflict (exit 5),
previously the unmapped generic Error (exit 1). The code fires when an
Agent's `system_memory_id` is NULL — a broken invariant, not a product
path — thrown before any write by agent revision group/list/create/publish/
restore/delete, chat start and `agent repair-system-memory`. Scripts
matching exit 1 for that specific code should handle exit 5 instead; the
underlying state and message are unchanged.

The code sits beside its `REVISION_PUBLISHED` / `REVISION_ONLY` siblings
(same Agent-state refusals, exit 5). It is named in the revision
group/list/create/publish/restore/rm help and in `agentic-usage.md`'s
revision and repair clauses, and pinned in `errors_test.go` plus the
revision test files. No other code's exit moved in this change.
