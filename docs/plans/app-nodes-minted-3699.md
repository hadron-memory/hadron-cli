# App node mint filter (cli#3699)

`app nodes --minted` sends `NodeFilter.minted: true`; `--minted=false` sends false and omission sends no key, including when another filter is present. The existing generated input already has a pointer and `omitempty`; no schema or query change is needed. The server combines the filter before pagination, treats nodes in encrypted memories as unminted, and excludes comments when either value is set. App scope, paging, output and server refusal mapping remain unchanged. The other filter gaps stay in #1697.

The fake GraphQL tests pin omission, both values, paging, malformed flag refusal and BAD_USER_INPUT/NOT_FOUND/FORBIDDEN. Red commit `50b79163b` fails because the flag is absent. This is a CLI exposure of the existing rule in `cor:dmo:120:10`, not a new platform rule; no spec change is needed.
