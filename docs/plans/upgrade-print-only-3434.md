# `hadron upgrade`, print-only (cli#3434)

Design as built for hadron-cli#3434: Holger asked for a command that "detects
the OS and prints instructions" (2026-11-30, team chat #161505). The first
version prints only. Self-update (the CLI downloading and replacing itself) is
out of scope and would be a later issue. Spec fit: FIT, no corpus rule
governs it (Victor, on the issue).

## What it does

`hadron upgrade [--json]` (`internal/cmd/upgrade`) reports:

- the installed version (`build.Version`) and the latest release, looked up
  with one unauthenticated GET of
  `https://api.github.com/repos/hadron-memory/hadron-cli/releases/latest`;
- OS and architecture (`runtime.GOOS/GOARCH`);
- the install method, and the POSIX commands that upgrade this copy.

It writes nothing, needs no sign-in and never builds the GraphQL client, so it
makes no Hadron call whatever `--server`/`--app` say. It exits 0 whenever it
ran, and that includes a failed lookup.

## Install-method detection

Detection picks a method only from provenance the build itself carries, never
from a version string or a directory alone. The local seat (cli#3644 F1) showed
both would guess wrong: a `make build` at a tag stamps a plain `vX.Y.Z`, and
`go build -o ~/go/bin/hadron` sits in GOBIN reporting `dev`.

| Method | Signal | Steps |
|---|---|---|
| `homebrew` | the resolved executable path contains `/Caskroom/hadron/` (the cask's install dir; the bin symlink resolves to it) | `brew upgrade --cask hadron`, plus the README's `brew trust` note |
| `release-archive` | a plain release version AND `build.Channel == "release"`, a new ldflag only `.goreleaser.yaml` sets; not under the Caskroom (the cask ships the same binary) | download archive + `checksums.txt`, check, extract, `install` at the current path |
| `go-install` | version `dev` AND the build info records this module's checksum (`debug.ReadBuildInfo().Main.Sum`). `go install <module>@<version>` builds from the module proxy and records `h1:…`; any build from a checkout records none (checked: a `go install …@v0.67.0` shows `mod … v0.67.0 h1:…`, a local build shows `(devel)` and no sum) | `go install github.com/hadron-memory/hadron-cli/cmd/hadron@latest` |
| `unknown` | anything else, including no readable path (a cask can't be ruled out without it) | every option, none picked |

Releases before this one carry no channel stamp, so an archive install of an
older release reads as `unknown` and lists every option. That is the safe
direction: the command never prints a replace step for a binary it cannot
place.

## Versions and the lookup

- Only a plain release version (`^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$`)
  is accepted as the latest version, and it is checked again after the lookup
  returns (acceptance 7). Anything else counts as a failed lookup: offline, a
  non-200 answer (GitHub's rate limit is 403/429), a malformed body, a missing
  or non-plain `tag_name`. `latestVersion` is then null and `lookupError` gives
  a fixed reason. The answer's body is never echoed.
- `upToDate` is set only when both versions are plain releases, compared
  numerically. A `dev` build is never current: `upToDate` is null
  (acceptance 2). When current, no steps are printed.
- The lookup goes through the Factory's plain `HTTPClient` (the bearer token is
  added only inside the GraphQL client) with only `Accept` and
  `User-Agent: hadron-cli`, and a 5 s timeout (Victor's FIT note: no token or
  auth header). The repo's command-test guard on that client refuses
  non-loopback hosts, so tests point `upgrade.ReleaseAPIURL` at a fake.

## The archive commands (acceptance 6, 8)

```sh
(
  set -e
  V=0.67.0
  F=hadron_${V}_linux_amd64.tar.gz
  B=https://github.com/hadron-memory/hadron-cli/releases/download/v$V
  cd "$(mktemp -d)"
  curl -fsSLO "$B/$F"
  curl -fsSLO "$B/checksums.txt"
  grep " $F\$" checksums.txt | sha256sum -c -
  tar -xzf "$F" hadron
  install -m 755 hadron '/home/u/.local/bin/hadron'
)
```

- Archive names follow goreleaser's default (`hadron_<v>_<os>_<arch>`, `.zip`
  on Windows), checked against the v0.67.0 release assets.
- `set -e` in a subshell: the checksum line's status is `sha256sum`'s (or
  `shasum -a 256 -c -` on macOS), so a mismatch, or no matching line, stops the
  commands before `install`. A test runs the printed commands in a real `sh`
  against a fake `curl`, for both a match and a mismatch, with a target path
  that contains a space and a quote.
- The path is single-quoted (`'` written as `'\''`). A path with a control
  character, or no path, is replaced by `"${HADRON_PATH:?…}"`. An unknown
  latest version becomes `V="${V:?…}"`. Both fail loudly if left unset.
- On Windows the commands are for Git Bash (`unzip`, `cp hadron.exe`,
  forward slashes, which Git Bash reads as the Windows path), with a WSL note (WSL
  names the drive `/mnt/c`, so the path is converted with `wslpath -u`; cli#3644
  blind F1) and a PowerShell note (`Get-FileHash`). A note points to
  the README's cosign step for the signature of `checksums.txt`.

## `--json`

`{currentVersion, latestVersion|null, latestUrl|null, releasesUrl, upToDate|null,
lookupError|null, os, arch, method, executable|null, shell: "posix", commands,
options: [{method, commands, notes}]}`. `commands` holds the detected method's
lines (`[]` when unknown or current). `options` holds the detected method, or
all three when unknown.

## Other surfaces

- The schema-skew hint (`internal/api/errors.go`) said `brew upgrade hadron`,
  which is wrong for the cask. It now says `` `hadron upgrade` shows how ``.
  Its pin is in `app_agent_provenance_1682_test.go`.
- `hadron version --help` now points to `hadron upgrade`.
- README "Upgrading" and `agentic-usage.md` have a synopsis line and a section.
- hadron-docs#905 documents it in the docs site, separately.
