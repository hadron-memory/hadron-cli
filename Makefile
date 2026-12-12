BIN        := bin/hadron
VERSION    ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT     ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE       ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS    := -s -w \
  -X github.com/hadron-memory/hadron-cli/internal/build.Version=$(VERSION) \
  -X github.com/hadron-memory/hadron-cli/internal/build.Commit=$(COMMIT) \
  -X github.com/hadron-memory/hadron-cli/internal/build.Date=$(DATE)

# Sibling checkout of hadron-server, used to refresh the schema snapshot.
# QUOTED at every use (@copilot): it is user-overridable, and an unquoted path
# containing a space word-splits — the export would then run in the wrong
# directory, or fail for a reason that names neither.
HADRON_SERVER_DIR ?= ../hadron-server
# Command (run inside HADRON_SERVER_DIR) that prints the server's GraphQL SDL to
# stdout. Overridable so CI can export without a full server install — the
# schema-drift workflow does a throwaway `npm install` of just tsx + graphql
# (typeDefs.ts is a self-contained SDL string, so those are the only deps).
SDL_EXPORT ?= pnpm -s tsx scripts/export-graphql-sdl.mjs

# The files in HADRON_SERVER_DIR each sibling-reading target actually consumes.
# scripts/sibling-source.sh reports uncommitted changes to THESE only: a shared
# checkout is dirty somewhere most of the time, and a guard that fires on the
# happy path only teaches people to bypass it.
#
# Each list names the path in BOTH server layouts: hadron-server#6153 moved
# src/ into per-module folders (src/composition, src/modules/<name>,
# src/tools/<name>), keeping the rest of each path. A path the checkout does
# not have matches nothing and reports nothing.
#
# hadron-server#6153 also holds the schema text in one file per module (each a
# typeDefs.ts in an api/graphql/schema folder, joined by the composition's), so
# the SDL list takes every module's part by pattern, as the tool lists do.
SDL_SOURCES   ?= src/api/graphql/schema/typeDefs.ts src/composition/api/graphql/schema/typeDefs.ts \
  src/shared/api/graphql/schema/typeDefs.ts \
  ':(glob)src/modules/*/api/graphql/schema/typeDefs.ts' ':(glob)src/tools/*/api/graphql/schema/typeDefs.ts' \
  scripts/export-graphql-sdl.mjs
# BOTH registries gen-tools-manifest.sh reads: the MCP server.tool() calls in
# every module under src/mcp (registration is split across modules, #901) and
# the RunToolDef names under the runner-tools directory. Listing only part of
# the generator's real inputs let uncommitted tools slip past the gate (PR #517
# review, Codex P2 + Copilot; the same gap for split MCP modules, #901).
# After #6153 both registries are split across the module folders, which the
# generator finds by pattern. The same patterns here are git pathspecs, QUOTED
# because of their parentheses: a bare src/modules/*/mcp would match no file
# beneath the directory, and :(glob) keeps * inside one path segment.
TOOLS_SOURCES ?= src/mcp src/lib/runner/tools \
  src/composition/mcp ':(glob)src/modules/*/mcp/**' ':(glob)src/tools/*/mcp/**' \
  src/composition/lib/runner/tools ':(glob)src/modules/*/lib/runner/tools/**' ':(glob)src/tools/*/lib/runner/tools/**'

.PHONY: build cross-build cross-test-build cross-vet test lint fmt generate schema schema-check tools-manifest tools-manifest-check help-inventory help-inventory-check help-inventory-revert-check conflict-markers-check premerge-pin-check coverage-matrix coverage-matrix-check unbound-ops unbound-ops-check clean

build:
	go build -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/hadron

# Every target .goreleaser.yaml builds (keep the two in step). CI builds only
# linux, so a unix-only identifier passed every check and first failed at the
# v0.32.0 tag (#1324).
CROSS_TARGETS := darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64

cross-build:
	@for t in $(CROSS_TARGETS); do \
	  echo "go build $$t"; \
	  GOOS=$${t%/*} GOARCH=$${t#*/} go build ./... || exit 1; \
	done

# cli#2315: cross-build compiles the PACKAGES for every release target, but not
# their TEST files, so a test file whose platform tag disagrees with its helper
# (patientKillWait, defined for unix only and called by untagged tests) failed to
# compile on Windows and nobody noticed. Compile the hostpoller test package for
# the non-linux release targets, without running it: cross-compilation only, no
# claim of native execution. One explicit command per target, no loop.
cross-test-build:
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/hostpoller
	GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/hostpoller
	GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go test -c -o /dev/null ./internal/hostpoller

# cli#2341: go vet type-checks the test files too. Vet every package for the
# non-linux release targets so a constraint (a unix-only test helper, a /proc
# assumption in code that builds for darwin) is enforced, not assumed. One
# explicit command per target, no loop. Compilation and vet only: no native
# execution is claimed.
cross-vet:
	GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 go vet ./...
	GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go vet ./...
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...

test:
	go test ./...

lint:
	golangci-lint run

# Apply the formatting `make lint` gates on (gofmt, per .golangci.yml).
fmt:
	golangci-lint fmt

# Regenerate genqlient code from the committed schema snapshot.
generate:
	go tool genqlient

# Refresh the schema snapshot from the hadron-server checkout, then
# regenerate. Requires hadron-server#259 (schema:export script).
# The export goes through write-if-produced.sh rather than a bare `>` redirect:
# the shell opens a redirect BEFORE the command runs, so a failing exporter left
# the committed snapshot at zero bytes while make reported only `Error 1`
# (hadron-cli#555). schema-check already had a backup and a trap; the target
# that is SUPPOSED to write had no guard at all.
#
# SDL_EXPORT reaches the script through a target-specific `export`, NOT as an
# argument, and that is load-bearing. It is a SHELL FRAGMENT — the drift
# workflow passes `npm install … 1>&2 && node_modules/.bin/tsx …`, and an
# exporter may contain quotes. Passed as `-- "$(SDL_EXPORT)"` the recipe's
# shell reparses it and strips the inner quotes before the script sees them
# (measured on GNU Make 3.81). The environment hands it over untouched, and the
# script's single `eval` then parses it exactly once — which is what the bare
# redirect did all along.
schema: export WRITE_IF_PRODUCED_CMD := $(SDL_EXPORT)
schema:
	@MAKECMDGOALS_HINT=schema bash scripts/sibling-source.sh "schema" $(SDL_SOURCES)
	@bash scripts/write-if-produced.sh schema/schema.graphql -C "$(HADRON_SERVER_DIR)"
	$(MAKE) generate

# Drift detector: rebuild the SDL from the server checkout and fail if the
# generated genqlient client would change — i.e. the committed snapshot is stale
# for an operation the CLI actually uses (an appId->appRef-style server rename,
# or a shape change to a type we select). Ignores server-side changes the CLI
# doesn't touch (genqlient normalizes those away), so it's low-noise. Restores
# the working tree afterward via a temp backup, so it's safe to run on a dirty
# tree too. The schema-drift workflow runs this nightly against a fresh server
# checkout.
#
# The export goes through write-if-produced.sh as well (#555), even though the
# trap already restores the snapshot: a generator that SUCCEEDS and prints
# nothing would otherwise empty the file, and the emptiness would then be
# reported as DRIFT — "CLI operations no longer typecheck" — which sends the
# reader to reconcile a schema change that never happened.
#
# The staleness test compares the regenerated client against the temp BACKUP,
# not against git. Comparing against HEAD would conflate "regeneration changed
# the client" (real drift) with "you have uncommitted generated code" (the
# normal state while adding an operation), so the target would cry drift at
# your own in-progress work until you committed it.
schema-check: export WRITE_IF_PRODUCED_CMD := $(SDL_EXPORT)
schema-check:
	@MAKECMDGOALS_HINT=schema-check bash scripts/sibling-source.sh "schema-check" $(SDL_SOURCES)
	@set -e; \
	bak=$$(mktemp -d); \
	cp schema/schema.graphql $$bak/schema.graphql; \
	cp internal/api/gen/generated.go $$bak/generated.go; \
	trap 'cp $$bak/schema.graphql schema/schema.graphql; cp $$bak/generated.go internal/api/gen/generated.go; rm -rf $$bak' EXIT; \
	bash scripts/write-if-produced.sh schema/schema.graphql -C "$(HADRON_SERVER_DIR)"; \
	if ! go tool genqlient; then \
	  echo "✗ schema drift: CLI operations no longer typecheck against the server SDL — run 'make schema' and reconcile."; \
	  exit 1; \
	fi; \
	if ! diff -q $$bak/generated.go internal/api/gen/generated.go >/dev/null 2>&1; then \
	  echo "✗ schema drift: the generated client is stale for an operation the CLI uses — run 'make schema' and commit."; \
	  echo "  internal/api/gen/generated.go: $$(diff $$bak/generated.go internal/api/gen/generated.go | grep -c '^<' || true) line(s) removed, $$(diff $$bak/generated.go internal/api/gen/generated.go | grep -c '^>' || true) added"; \
	  exit 1; \
	fi; \
	echo "✓ generated client in sync with $(HADRON_SERVER_DIR)"

# Refresh the registered-tool manifest (internal/cmd/spec/mcp-tools.txt) from the
# hadron-server checkout — the union of the MCP + runner tool registries that
# `hadron spec check-tools` embeds. Regenerate whenever server tools are added,
# removed, or renamed. The hand-maintained internal/cmd/spec/mcp-tools-ignore.txt
# (known non-tool hadron_* identifiers) is separate and NOT touched here.
# Same redirect hazard as `schema`, and found by looking rather than by being
# bitten: a failing generator here emptied the manifest `spec check-tools`
# embeds, which would then report every server tool as missing.
tools-manifest: export WRITE_IF_PRODUCED_CMD := bash scripts/gen-tools-manifest.sh
tools-manifest:
	@MAKECMDGOALS_HINT=tools-manifest bash scripts/sibling-source.sh "tools-manifest" $(TOOLS_SOURCES)
	@HADRON_SERVER_DIR="$(HADRON_SERVER_DIR)" bash scripts/write-if-produced.sh internal/cmd/spec/mcp-tools.txt

# Drift detector for the tool manifest: regenerate from the server checkout and
# fail if the committed internal/cmd/spec/mcp-tools.txt is stale — the tool renamed/added
# out from under a spec that cites it (the h-* shorthand rot that motivated
# `spec check-tools`, #240). Restores the working tree afterward, so it is safe
# to run on a dirty tree too. The schema-drift workflow runs this nightly
# against a fresh server checkout.
#
# Routed through write-if-produced.sh for the same reason schema-check is (#555):
# a silent-empty generator would otherwise be reported as "hadron-server's tool
# set changed", i.e. as every tool having been removed.
#
# Compares against the temp BACKUP rather than git, for the same reason
# schema-check does: comparing against HEAD would report drift for an
# uncommitted manifest you had just regenerated yourself.
tools-manifest-check: export WRITE_IF_PRODUCED_CMD := bash scripts/gen-tools-manifest.sh
tools-manifest-check:
	@MAKECMDGOALS_HINT=tools-manifest-check bash scripts/sibling-source.sh "tools-manifest-check" $(TOOLS_SOURCES)
	@set -e; \
	bak=$$(mktemp -d); \
	cp internal/cmd/spec/mcp-tools.txt $$bak/mcp-tools.txt; \
	trap 'cp $$bak/mcp-tools.txt internal/cmd/spec/mcp-tools.txt; rm -rf $$bak' EXIT; \
	HADRON_SERVER_DIR="$(HADRON_SERVER_DIR)" bash scripts/write-if-produced.sh internal/cmd/spec/mcp-tools.txt; \
	if ! diff -q $$bak/mcp-tools.txt internal/cmd/spec/mcp-tools.txt >/dev/null 2>&1; then \
	  echo "✗ tool-manifest drift: hadron-server's tool set changed — run 'make tools-manifest' and commit."; \
	  diff -u $$bak/mcp-tools.txt internal/cmd/spec/mcp-tools.txt || true; \
	  exit 1; \
	fi; \
	echo "✓ tool manifest in sync with $(HADRON_SERVER_DIR)"

# The help audit's command-tree inventory (#1050): one row per command page,
# read by walking `hadron <path> --help` on the freshly built binary. The
# generator keeps the human columns (evaluator, result, finding) by path, so a
# refresh resets a row only when its help hash changes; legacy rows are seeded
# without discarding assessments. Written through write-if-produced.sh like
# the other generated artifacts (#555): a failing walk leaves the file alone.
help-inventory: export WRITE_IF_PRODUCED_CMD := HADRON_BIN=bin/hadron HELP_INVENTORY_EXISTING=docs/help-inventory.md bash scripts/gen-help-inventory.sh
help-inventory: build
	@bash scripts/write-if-produced.sh docs/help-inventory.md

# Drift detector for the inventory: regenerate from the built binary and fail if
# the committed tree rows differ (a command added, renamed or removed without a
# refresh). The whole file is compared: it carries no commit or version pin
# (cli#2310), so two PRs that regenerate it never conflict on one. Not part of per-PR CI: a PR that adds a
# command would otherwise fail on a file it has no reason to touch. Run it when
# you pin or re-read the inventory.
help-inventory-check: build
	@set -e; \
	tmp=$$(mktemp); trap 'rm -f $$tmp' EXIT; \
	HADRON_BIN=bin/hadron HELP_INVENTORY_EXISTING=docs/help-inventory.md bash scripts/gen-help-inventory.sh > $$tmp; \
	[ -s $$tmp ] || { echo "✗ help-inventory: the generator produced nothing"; exit 1; }; \
	if ! diff -u docs/help-inventory.md $$tmp; then \
	  echo "✗ help-inventory drift: the command tree changed — run 'make help-inventory' and commit."; \
	  exit 1; \
	fi; \
	echo "✓ help inventory matches the command tree"

# cli#2648: help-inventory-check diffs the committed file against a regeneration
# that carries the committed human columns across, so it never compares against
# the base: a bad merge resolution of docs/help-inventory.md that puts assessed
# rows back to unread with their hashes unchanged is self-consistent and nothing
# notices (#2578: 78 rows). This compares the inventory at HEAD with the one at
# the MERGE BASE of HEAD and origin/main (not current main: a PR merely behind
# main would fail for main's newer flips) and names each row that lost its
# evaluator, result or finding while its hash held, and (cli#2699) each assessed
# row that was DELETED while its command still exists in the live cobra command
# tree (the tool builds the CLI's own root in-process from the checked-out code;
# a row deleted together with its command passes). help-inventory-check, which is
# not in per-PR CI (cli#2310), caught such a deletion only when someone ran it.
# BASE and HEAD override the refs; CI passes the PR head sha.
help-inventory-revert-check:
	@go run ./scripts/helpinventoryrevert -base $(or $(BASE),origin/main) -head $(or $(HEAD),HEAD)

# cli#3446: fail on a committed conflict-marker line in any tracked file. CI runs
# it on every push and pull request; the rule and its exit codes are in the script.
conflict-markers-check:
	@bash scripts/check-conflict-markers.sh

# cli#3393: fail while schema/SOURCE still carries a PRE-MERGE PIN block (the snapshot of an
# unmerged server PR head). CI runs it on a pull request that is not a draft; the Release
# workflow runs it before goreleaser. The rule and its exit codes are in the script.
premerge-pin-check:
	@bash scripts/check-premerge-pin.sh

# The CLI coverage matrix (#1334, #66; cor:api:240:02): every Query and
# Mutation field mapped to the command that reaches it, the issue tracking the
# gap, or an exclusion with its reason, plus the arguments and filter fields a
# reached operation leaves out. What is REACHED is derived from the code (an
# operation document plus a production call); only the dispositions are
# written by hand, and a regeneration carries them across. A refresh that adds
# a field shows up as an added UNCLASSIFIED line in review.
#
# Via a TEMP file, not a redirect onto the matrix: the generator harvests the
# existing dispositions out of that same file to carry them across a regen,
# and `> internal/api/coverage-matrix.txt` truncates it before the program ever
# runs — so a plain redirect silently dropped every disposition.
coverage-matrix:
	go run ./scripts/unboundops > internal/api/coverage-matrix.txt.tmp
	mv internal/api/coverage-matrix.txt.tmp internal/api/coverage-matrix.txt

# Drift detector for the above — fails when the matrix is stale (the schema or
# the code changed what the CLI reaches), a line is UNCLASSIFIED, or a
# disposition contradicts the code (a gap on a field a command now reaches).
# Offline: it reads the committed snapshot, not the server checkout. That each
# named command and flag exists is TestCoverageMatrixNamesRealCommands.
coverage-matrix-check:
	@go run ./scripts/unboundops -check

# The names this check had before the matrix replaced unbound-ops.txt (#1334).
unbound-ops: coverage-matrix
unbound-ops-check: coverage-matrix-check

clean:
	rm -rf bin
