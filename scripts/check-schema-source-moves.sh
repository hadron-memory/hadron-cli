#!/usr/bin/env bash
# PR guard: a change to schema/schema.graphql must move schema/SOURCE's server_sha
# (hadron-cli#3351).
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
# Exit 0: schema.graphql unchanged, or server_sha changed with it.
# Exit 1: schema.graphql changed and server_sha did not.
# Exit 2: the guard could not judge (bad usage, unknown ref, a SOURCE without exactly
#         one server_sha= line, a head server_sha that is not 40 lowercase hex). It
#         never passes by default.
# It judges the same from any directory of the work tree (top-anchored pathspec).
# A deliberate re-export at the SAME server_sha is refused (exit 1) by design: see
# "Re-exporting at the same server_sha" in schema/SOURCE for the route.
set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "usage: check-schema-source-moves.sh <base-ref> <head-ref>" >&2
  exit 2
fi
base_ref=$1
head_ref=$2

git rev-parse --verify --quiet "$base_ref^{commit}" >/dev/null || { echo "check-schema-source-moves: unknown ref $base_ref" >&2; exit 2; }
git rev-parse --verify --quiet "$head_ref^{commit}" >/dev/null || { echo "check-schema-source-moves: unknown ref $head_ref" >&2; exit 2; }
base=$(git merge-base "$base_ref" "$head_ref") || { echo "check-schema-source-moves: no merge base between $base_ref and $head_ref (a shallow clone? fetch the history)" >&2; exit 2; }

if git diff --quiet "$base" "$head_ref" -- ':(top)schema/schema.graphql'; then
  echo "schema/schema.graphql unchanged: nothing to pin."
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
before=$(sha_at "$base") || exit 2
after=$(sha_at "$head_ref") || exit 2

# An emptied, TODO, spaced, CRLF or uppercase value would otherwise count as "moved".
if ! [[ $after =~ ^[0-9a-f]{40}$ ]]; then
  echo "check-schema-source-moves: schema/SOURCE server_sha at $head_ref must be 40 lowercase hex characters (a full commit SHA), got '$after'" >&2
  exit 2
fi

if [ "$before" = "$after" ]; then
  echo "::error file=schema/SOURCE::schema/schema.graphql changed but schema/SOURCE server_sha did not (still $before). The snapshot is the export of the commit server_sha names: refresh it with the refresh-the-schema-snapshot skill and record that commit (hadron-cli#3351)."
  echo "schema/schema.graphql changed but schema/SOURCE server_sha did not move (still $before)." >&2
  exit 1
fi
echo "schema/schema.graphql and server_sha moved together: $before -> $after"
