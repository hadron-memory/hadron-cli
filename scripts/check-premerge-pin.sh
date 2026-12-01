#!/usr/bin/env bash
# Gate: schema/SOURCE must carry no active PRE-MERGE PIN block (hadron-cli#3393).
#
# While a paired server change is unmerged, schema/SOURCE may name that PR's head under a
# block whose first line starts "# PRE-MERGE PIN" (the precedents are cli#3328 and #3391).
# The exit is a manual step: re-export at the hadron-server main sha, delete the block,
# before the ready call. Nothing enforced it, so a release or a ready PR could carry a
# snapshot of a server commit that is not on main. CI runs this on a tag build (the Release
# workflow) and on a pull request that is not a draft, so the pin may live in a draft and
# stops the PR at ready.
#
# A block is a line that STARTS with "#", optional spaces, then PRE-MERGE PIN. The same words
# inside the file's header prose (mid-line) are not a block.
#
# usage: check-premerge-pin.sh   (from anywhere inside the work tree)
# Exit 0: no block.
# Exit 1: at least one block line, each printed as schema/SOURCE:line:text.
# Exit 2: the gate could not judge (not a git work tree, no schema/SOURCE). It never passes
#         by default.
set -euo pipefail
export LC_ALL=C

root=$(git rev-parse --show-toplevel) || {
  echo "check-premerge-pin: not inside a git work tree, so nothing was judged" >&2
  exit 2
}
source_file="$root/schema/SOURCE"
[ -f "$source_file" ] || {
  echo "check-premerge-pin: schema/SOURCE is missing, so nothing was judged" >&2
  exit 2
}

rc=0
hits=$(grep -n -E '^#[[:space:]]*PRE-MERGE PIN' "$source_file") || rc=$?
case $rc in
  1)
    echo "check-premerge-pin: schema/SOURCE carries no PRE-MERGE PIN block."
    exit 0
    ;;
  0) ;;
  *)
    echo "check-premerge-pin: grep failed (status $rc), so nothing was judged" >&2
    exit 2
    ;;
esac

# The text is file content a pull request controls: dropping CR keeps each finding on its
# own line.
printf '%s\n' "$hits" | tr -d '\r' | sed 's|^|schema/SOURCE:|' >&2
echo "check-premerge-pin: schema/SOURCE still carries a PRE-MERGE PIN block (hadron-cli#3393)." >&2
echo "Exit the pin before the ready call or a release: re-export at the hadron-server main sha (skill refresh-the-schema-snapshot), name it as server_sha and delete the block." >&2
exit 1
