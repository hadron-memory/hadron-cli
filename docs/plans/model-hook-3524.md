# The launcher installs the model-report hook (hadron-cli#3524, server#5791 slice 2)

Design as built. Gate: CHECKED T1 (7313692697), released after #3523; scope question 7319521504; coordinator ruling to include transcript recording, subject to the change manager's amendment.

## Why three parts
`sync-model` reads only the transcript the bound session recorded (`model-report-b1.md`). A hook alone therefore reports nothing. The slice ships:

1. **Hook install** (`internal/hostpoller/modelhook.go`), before every launch through `orcaStart` and the relaunch path.
2. **Full-id rule:** the first prompt drops `--model` when `modelreport.IsAlias` says so. The list is the one the bind uses (#3523), moved to `internal/modelreport` so both share it.
3. **Transcript recording:** the launch sets `HADRON_RECORD_TRANSCRIPT=<tool>`; `session start` and its resume then record `modelreport.OwnTranscript(tool)`.

## Hook files
Claude family: `<worktree>/.claude/settings.local.json`. Codex: `hooks.json` in the account profile's `codex_home`, else the worker's; with neither the launched agent's Codex home is unknown and nothing is written. A Codex home inside a Git worktree (symlinks resolved) is refused: nothing there is checked against that repository.

## Writing safely
The hook is a report (`cor:agt:060:04`), so no failure stops a launch; each is logged. The install's Git runs share a 30 s deadline. The worktree is agent-writable: all access goes through `os.Root`, a symlinked file or directory is refused, the file is replaced by rename, and an unreadable, blank or differently shaped config is never replaced. Just before the rename the old file is read again; if it changed, the new one is dropped. A tracked file is not edited. A file the poller creates that Git does not ignore is added to the repository's `info/exclude` (shared by its worktrees), because an untracked file would refuse the next workspace reset and the worktree's removal; if a negated rule still shows it, nothing is written. When no hook ends up written, the added rule is taken back: it is found by position (what the install wrote is still the start of the file; another writer's lines after it stay), and a file rewritten from the top is left as it is. A rewrite keeps every key and number, not key order or comments.

## Recording rule
The tool's own session id (`CLAUDE_CODE_SESSION_ID`, `CODEX_THREAD_ID`) names the file; the marker names the tool, so an inherited id of the other tool is never used. The id must be a UUID; exactly one regular file must match; the walk opens each child directory only if it is the plain directory it just saw (no link, same inode), and the path found is checked part by part before it is returned; a swap in the moments between those checks, or after the path is returned, is not caught here, and `sync-model` checks the recorded path against the transcript root again; an unreadable directory counts as not proven. An explicit `--transcript`, empty included, wins. `sync-model`'s checks are unchanged. The marker is scrubbed from any inherited environment.

Verified on this host (2026-12-01): codex-cli 0.171.0 sets `CODEX_THREAD_ID` to the rollout's `session_meta` id and both real files were found and read; Claude Code 2.1.333 runs a Stop hook from a linked worktree's own `settings.local.json`, also when the main checkout has that file, and its payload's `transcript_path` is the `projects/<project>/<session id>.jsonl` layout.

## Spec reach
No new citation: this automates the report `cor:agt:060:04` (Proposed) already describes and decides nothing another repository must match.

## Limits
- Codex runs a non-managed hook only once trusted (`/hooks`); the poller does not trust it.
- A relaunch recovers and does not bind, so its new transcript is not recorded: its hook reports nothing and the recorded model stays.
- The same holds after a context reset or `/clear` until a `session start` runs again.
- Workers started outside the poller stay manual.
- Neither tool offers a lock the poller could share, as far as we know (not verified): an edit landing between the last re-read and the rename is still lost.
