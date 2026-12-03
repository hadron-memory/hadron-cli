# Sync reports can use version 4

Unreleased (cli#3527): `hadron memory get --json` and `hadron memory sync pull
--json` can return `syncReport.version: 4` alongside versions 1 to 3. Scripts
reading recorded reports should handle all four. Version 4 (cor:int:010:01,
written by hadron-server#5753) is version 3 plus one entry kind:

- `reserved_key` with the code `JSON_KEY_RESERVED`, for a Git file skipped
  because of a reserved key; the text output labels it `reserved key`. The entry
  carries its loc and code only: the CLI prints and returns no key path and no
  value.

The kind and code are closed to version 4: a version 1, 2 or 3 report carrying
them is unavailable, as is version 5 or later. A version 4 failed report reads
as version 3 does (the server does not write one; this is reader tolerance).
An unknown version, kind, code, or kind/code pairing still makes the whole
report unavailable. Before this change a version 4 report read as `report
unavailable`; exit behaviour is unchanged (a failed report still exits 1 on
`sync pull`). This note records CLI acceptance, not a claim about a deployment,
and does not publish a release. The CLI needs no particular server version:
it reads a version 4 report only when the server writes one.
