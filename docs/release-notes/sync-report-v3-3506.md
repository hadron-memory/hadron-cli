# Sync reports can use version 3

Unreleased (cli#3506): `hadron memory get --json` and `hadron memory sync pull
--json` can return `syncReport.version: 3` alongside versions 1 and 2. Scripts
reading recorded reports should handle all three. Version 3 (cor:int:010:01,
written by hadron-server#5154) is version 2 plus:

- the `oversize` entry kind with the code `NODE_CONTENT_TOO_LARGE`, for a Git
  file over the node-content ceiling; the text output labels it `too large`;
- the failed-report code `OWNER_LIMIT_REACHED`, for a sync refused at the
  owner's `nodes` limit (`sync: last sync failed (OWNER_LIMIT_REACHED)`).

Both are closed to version 3: a version 1 or 2 report carrying either is
unavailable, as is version 5 or later (version 4 is read since hadron-cli#3527).
An unknown version, kind, code, or kind/code pairing still makes the whole report unavailable.
Before this change both version 3 reports read as `report unavailable`; exit
behaviour is unchanged (a failed report still exits 1 on `sync pull`). This note
records CLI acceptance, not a claim about a deployment, and does not publish a
release.
