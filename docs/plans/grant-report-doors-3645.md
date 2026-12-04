# Grant-request report from the other install doors (cli#3645)

Design as built. Server: hadron-server#5525, merged as #6037 (75c315ebd5).

## What changed

`app install`, `agent clone`, `agent import publish` and `agent subscription add`
call the successor mutations (`createAppWithGrantReport` ×3 documents for the
settings and policy variants, `cloneAgentWithGrantReport`,
`publishAgentImportWithGrantReport`, `createAgentOrgGrantWithGrantReport`) and
print the grant-request report beside their own line. `installAgentIntoApp`
(cli#3377) is unchanged. `addAgentToApp` has no CLI call site (`app agent add`
uses `installAgentIntoApp`), so its successor is not used.

- Schema snapshot: main already carries the `*WithGrantReport` fields (refresh to hadron-server cc619a9b20, #3610); this change builds on it and adds no snapshot change.
- One fragment, `GrantReportFields` (`internal/api/queries/grant_report_3645.graphql`),
  so the four successors share one generated report type; entries carry `appId`.
- `internal/cmdutil/grant_report.go`: `GrantReportFrom` (converter), `GrantReportOutcome`
  (embedded in each command's DTO), `WriteGrantReportOutcome`, `WithGrantReportFallback`.

## Rulings from the FIT (Victor, cor:acl:140:01)

1. The report covers only Apps the caller manages: an empty report reads "none
   reported (… this does not mean nothing was written)", never "no requests".
   Skipped entries are shown with their reasons — the report is the only copy.
2. The legacy mutation runs ONLY after the framework's unknown-field refusal of
   the successor (`api.IsFrameworkValidationOnlyFor`: code
   `GRAPHQL_VALIDATION_FAILED`, the name read from the rejected-field position,
   every error in the envelope). Nothing ran, so it cannot double-create. Every
   other failure is returned as is, never retried: the write may have committed.
   The same envelope may also reject the report fragment's newer pieces (`appId`, the report types) on a server older than the successor; those names, and only those, are tolerated beside the successor's own rejection (`api.IsFrameworkValidationRejectingSuccessor`, blind F1).
   On fallback the text says "no report from this server".

## Decisions beyond the FIT

- `--json` gains `grantRequestsStatus` = `reported` | `unavailable` | `missing`
  and, when a report came back, `grantRequests`. Additive; agents key on the status.
- The write has already committed when the report is read, so an unreadable
  report never fails the command: an unknown skip reason is shown with its value
  and flagged; a null report (a contract break) is `missing`, flagged in text,
  exit 0. (`installAgentIntoApp` keeps its older exit-1 behaviour.)
- Wording for the fallback avoids the phrase "no grant requests".

## Tests

`internal/cmd/grant_report_3645_test.go`, all four doors: successor used and
rendered (text and JSON, every bucket, appId, each skip reason); empty never
claims "no requests"; fallback only on the unknown-field refusal; no fallback
and one call after a typed refusal, an internal error, a quoted-name-only
validation message, a mixed envelope and a code-less message; missing report;
unknown skip reason. Mutants checked: always-fallback, and the loose
`IsGraphQLValidationFor` predicate, each fail the no-fallback pins.

The shared fakes answer a successor from the legacy fixture (`grantReportAsLegacy`,
`root_test.go`), so the older tests of these commands keep testing refs, wire
variables and refusals; the successor itself is stubbed by name in the new tests.
