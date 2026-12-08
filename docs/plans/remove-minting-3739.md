# Remove minting, client leg (cli#3739)

Minting is removed from the platform. hadron-server#6252 stopped the server
minting; hadron-server#6253 removes the schema fields. This CLI change must
ship between the two.

## Removed

- Commands `spec mint` and `node mint`.
- Flags `--minted` / `--unminted` on `spec list` and `app nodes`.
- Mint marks on `node get`, `spec get|list|describe|document` (human and
  `--json`: `mintStatus`, `mintStates`), and `corpusState` / `mintedAt` on
  `spec describe`.
- The mint hints after approval.

## Compatibility with a server that still mints

- No operation asks for a mint field, so a stored mint mark is never shown.
- `spec replace` always previews through the governed spec door. If that server
  refuses it (`SEARCH_REPLACE_NOT_DRAFT`, or no such mutation) on the first
  preview, the generic door is used. A refused apply is never retried on the
  other door. `SEARCH_REPLACE_MIXED_CORPUS` is not such a refusal: it means the
  selection is not wholly in the memory, and the generic door has no memory
  scope. A compatibility refusal counts only when every error in the answer is
  one; the same holds for the lint refusal below.
- `spec lint` always asks for unresolved references. A refusal with
  `SPEC_CORPUS_NOT_DRAFT` means no such findings, as before.
- `spec lint` and `spec describe` scan for placeholders on every corpus now that
  there is no draft state to gate on.

## Until hadron-server#6253

`NodeFilter.minted` keeps `omitempty`, so it is never sent. The schema snapshot
and generated types still hold the fields.

## The pin

`internal/cmd/remove_minting_3739_test.go` greps the source and docs for the
mint surface and checks the generated operation documents. Its exemptions are
listed in the test: unrelated minting (tokens, keys, tickets, ids, URNs), the
ledger status word `Codified (unminted)`, and the coverage-matrix rows for the
deprecated server arguments.
