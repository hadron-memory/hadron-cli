#!/usr/bin/env bash
# PR guard: a change to schema/schema.graphql must move schema/SOURCE's server_sha
# (hadron-cli#3351), and a changed schema/SOURCE must name a well-formed one, 40
# lowercase hex (hadron-cli#3371). Only the format is checked here: that the sha matches
# the snapshot bytes is the nightly snapshot-reproduces job's check.
#
# The snapshot is the export of ONE hadron-server commit, the one server_sha names
# (see schema/SOURCE). cli#3336 refreshed the snapshot and left server_sha behind,
# nothing on the PR caught it, and the nightly snapshot-reproduces job then failed on
# every run until cli#3347 repinned it. This is the cheap, token-free half: it reads
# git only, so it also runs on fork PRs. The full export-and-compare stays in the
# nightly schema-drift workflow.
#
# usage: check-schema-source-moves.sh <base-ref> <head-ref>
#
# What the PR changed is judged from the merge base of the two refs, so main moving
# the snapshot after the PR branched is not counted as the PR's change.
# Exit 0: neither file changed, or schema.graphql unchanged and SOURCE's server_sha
#         valid, or server_sha changed with schema.graphql.
# Exit 1: schema.graphql changed and server_sha did not.
# Exit 2: the guard could not judge (bad usage, unknown ref, a SOURCE without exactly
#         one server_sha= line, a head server_sha that is not 40 lowercase hex). It
#         never passes by default. The 40-hex rule applies whenever schema/SOURCE
#         changed, with or without the schema: a SOURCE-only edit to TODO is refused.
# It judges the same from any directory of the work tree (top-anchored pathspec).
# A deliberate re-export at the SAME server_sha is refused (exit 1) by design: see
# "Re-exporting at the same server_sha" in schema/SOURCE for the route.
set -euo pipefail
# The hex check below and the messages the tests read must not depend on the locale
# ([0-9a-f] ranges and git/grep wording differ outside C).
export LC_ALL=C

if [ "$#" -ne 2 ]; then
  echo "usage: check-schema-source-moves.sh <base-ref> <head-ref>" >&2
  exit 2
fi
base_ref=$1
head_ref=$2

git rev-parse --verify --quiet "$base_ref^{commit}" >/dev/null || { echo "check-schema-source-moves: unknown ref $base_ref" >&2; exit 2; }
git rev-parse --verify --quiet "$head_ref^{commit}" >/dev/null || { echo "check-schema-source-moves: unknown ref $head_ref" >&2; exit 2; }
base=$(git merge-base "$base_ref" "$head_ref") || { echo "check-schema-source-moves: no merge base between $base_ref and $head_ref (a shallow clone? fetch the history)" >&2; exit 2; }

# git diff --quiet exits 0 (same), 1 (differs) and anything else on a git error; an
# error must not read as "changed" (or, worse, let a later step pass), so it is exit 2.
changed() {
  local rc=0
  git diff --quiet "$base" "$head_ref" -- "$1" || rc=$?
  case $rc in
    0) echo 0 ;;
    1) echo 1 ;;
    *) echo "check-schema-source-moves: git diff failed (status $rc) for $1" >&2; return 2 ;;
  esac
}
schema_changed=$(changed ':(top)schema/schema.graphql') || exit 2
source_changed=$(changed ':(top)schema/SOURCE') || exit 2
if [ "$schema_changed" = 0 ] && [ "$source_changed" = 0 ]; then
  echo "schema/schema.graphql and schema/SOURCE unchanged: nothing to pin."
  exit 0
fi

# The one server_sha= value of schema/SOURCE at a revision.
sha_at() {
  local rev=$1 text n
  text=$(git show "$rev:schema/SOURCE" 2>/dev/null) || { echo "check-schema-source-moves: schema/SOURCE is missing at $rev" >&2; return 2; }
  n=$(printf '%s\n' "$text" | grep -c '^server_sha=' || true)
  [ "$n" = 1 ] || { echo "check-schema-source-moves: schema/SOURCE must name server_sha= exactly once at $rev (found $n)" >&2; return 2; }
  printf '%s\n' "$text" | sed -n 's/^server_sha=//p'
}
after=$(sha_at "$head_ref") || exit 2

# An emptied, TODO, spaced, CRLF or uppercase value would otherwise count as "moved".
if ! [[ $after =~ ^[0-9a-f]{40}$ ]]; then
  # The value is file content a PR controls: escape it as a workflow command expects.
  escaped=${after//'%'/%25}; escaped=${escaped//$'\r'/%0D}; escaped=${escaped//$'\n'/%0A}
  echo "::error file=schema/SOURCE::schema/SOURCE server_sha must be 40 lowercase hex characters (a full commit SHA), got '$escaped' (hadron-cli#3371)."
  echo "check-schema-source-moves: schema/SOURCE server_sha at $head_ref must be 40 lowercase hex characters (a full commit SHA), got '$after'" >&2
  exit 2
fi

if [ "$schema_changed" = 0 ]; then
  echo "schema/schema.graphql unchanged; schema/SOURCE server_sha is a full commit SHA: $after"
  exit 0
fi

# The base value is needed only now: a PR that repairs a SOURCE broken on main, and
# leaves the schema alone, has returned above.
before=$(sha_at "$base") || exit 2
if [ "$before" = "$after" ]; then
  echo "::error file=schema/SOURCE::schema/schema.graphql changed but schema/SOURCE server_sha did not (still $before). The snapshot is the export of the commit server_sha names: refresh it with the refresh-the-schema-snapshot skill and record that commit (hadron-cli#3351)."
  echo "schema/schema.graphql changed but schema/SOURCE server_sha did not move (still $before)." >&2
  exit 1
fi
echo "schema/schema.graphql and server_sha moved together: $before -> $after"
