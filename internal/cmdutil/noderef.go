package cmdutil

import (
	"regexp"
	"strings"

	"github.com/Khan/genqlient/graphql"
	urnlib "github.com/hadron-memory/urn-lib-go"
	"github.com/spf13/cobra"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// reNodeID matches an opaque node id as the server mints them: 32 lowercase
// hex characters.
var reNodeID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// IsBareID reports whether ref has the shape of an opaque platform id — 32
// lowercase hex characters — rather than a name, loc, or URN.
//
// This is the rule IsNodeID applies to nodes, named for what it actually tests
// so that entities with NO URN yet — a Scope, a Channel (spec 049 says "no URN
// yet" for both) — can share it instead of copying the regex. The point is that
// the shape lives in ONE place and cannot drift between two copies.
//
// It is NOT a claim about every Hadron id: an App id may also be a 25-character
// CUID, which IsAppID accepts explicitly (see appref.go). Use this only where
// the accepted id form really is the 32-hex one.
//
// See IsNodeID for why the rule is deliberately NOT widened to CUIDs.
func IsBareID(ref string) bool {
	return reNodeID.MatchString(strings.TrimSpace(ref))
}

// IsNodeID reports whether ref is a bare node id rather than a URN or loc.
//
// Every --json surface prints these (`id`, and `otherNodeId` on each edge) and
// both node(ref:) and nodeBatch(refs:) accept them, so a ref the CLI just
// emitted has to be feedable straight back (#336). It is matched by SHAPE, not
// merely by "contains no colon": a bare loc typed without -m (`start-here`) is
// also colon-free, and treating that as an id would swap a usage error naming
// -m for a bare "not found".
//
// Note resolveUrn does NOT accept an id — it returns null for one — so callers
// short-circuit rather than round-tripping.
//
// NOT widened to the CUID the schema also names as a PK form ("PK (CUID /
// 32-char hex)"). A CUID-shaped rule — letter-led lowercase alphanumeric — is
// indistinguishable from an ordinary loc, and would capture 16 real ones in the
// sampled memories, including `preflight`, `instructions`, `conventions` and
// `findings`: `node get preflight` would stop reporting "pass -m" and start
// reporting "not found". Nothing is lost by the narrow gate — a CUID-backed
// node is still addressable by its URN — whereas widening breaks refs that work
// today.
func IsNodeID(ref string) bool {
	return IsBareID(ref)
}

// IsEntityID reports whether ref has the shape of a server id of EITHER form the
// server's own shape rule accepts (hadron-server src/lib/entityRef/shape.ts
// `isId`): the 32-hex id or a Prisma CUID.
//
// Use it ONLY where a colon-free token cannot also be a bare loc — a flag that
// takes an id or a fully-qualified URN and has no -m to compose a loc with.
// Everywhere else IsNodeID's narrow gate is the right one, for the reason its
// doc gives.
func IsEntityID(ref string) bool {
	ref = strings.TrimSpace(ref)
	return reNodeID.MatchString(ref) || reAppIDCuid.MatchString(ref)
}

// IsQualifiedNodeRef reports whether ref already names its own memory — a
// scheme-prefixed URN (hrn:node:/urn:node:) or the legacy fully-qualified
// <org>::<memory>::<loc>. It is the same grammar ResolveNodeURN accepts, in
// predicate form.
//
// ResolveNodeRef and BatchNodeRef gate on it themselves: a qualified ref passes
// through unchanged even when a memory is supplied, and only a bare loc is
// composed into that memory (hadron-cli#2300). Before that, the helpers
// composed a qualified ref INTO the memory
// (`hrn:node:acme.com:kb:hrn:node:other.org:dev:x`, resolving to nothing), so
// some callers still gate on it and pass an empty memory; that is now
// redundant but harmless.
//
// A bare node id is NOT covered here and needs no gate: ResolveNodeRef
// short-circuits on IsNodeID before -m is considered.
func IsQualifiedNodeRef(ref string) bool {
	ref = strings.TrimSpace(ref)
	return urnlib.HasSchemePrefix(ref) || strings.Count(ref, "::") >= 2
}

// EdgeDisplay is the human handle for an edge: its name, or its loc when the
// name is empty (spec 037 — an edge's name is optional, its loc is the
// identity, so a nameless edge still prints something addressable).
func EdgeDisplay(name *string, loc string) string {
	if name != nil && *name != "" {
		return *name
	}
	return loc
}

// ResolveNodeRef resolves a node reference into a node ID. With an empty
// memory it requires a fully-qualified URN (ResolveNodeURN). With a memory
// (the `org::memory` form, optionally hrn:/urn:-prefixed) a bare-loc ref is a
// loc within that memory: a node URN is just <org>::<memory>::<loc>, so the two
// are joined and resolved. An id, an event code URN and a qualified node ref
// (IsQualifiedNodeRef) are never composed: -m does not apply to them.
func ResolveNodeRef(cmd *cobra.Command, client graphql.Client, memory, ref string) (string, error) {
	// An event code URN names its own agent and register entry, so -m has
	// nothing to compose onto it (#1138, #3255); it goes to the server as typed.
	if IsEventCodeRef(ref) {
		return ResolveNodeURN(cmd, client, ref)
	}
	// An id is unambiguous by shape, so it wins before -m is considered:
	// otherwise `node get <id> -m <memory>` would compose the id into a loc and
	// look up a node that doesn't exist. -m is simply redundant here.
	if IsNodeID(ref) {
		return strings.TrimSpace(ref), nil
	}
	// A qualified ref names its own memory, so -m has nothing to compose onto
	// it: it resolves where it lives, as without -m (hadron-cli#2300,
	// cor:urn:010:02). -m composes only a bare loc.
	if IsQualifiedNodeRef(ref) {
		return ResolveNodeURN(cmd, client, ref)
	}
	if memory = strings.TrimSpace(memory); memory != "" {
		loc := strings.TrimSpace(ref)
		if loc == "" {
			return "", exitcode.Newf(exitcode.Usage, "a bare node loc is required with -m/--memory hrn:mem:<root>:<slug>")
		}
		// A memory ID names its memory by key, so it is read first (cli#3000):
		// every other spelling composes below exactly as before.
		var err error
		if memory, err = ResolveMemoryRefForNodes(cmd, client, memory); err != nil {
			return "", err
		}
		// A simple <org>::<slug> memory + a bare loc composes a canonical
		// grammar-v2 flat node URN (hrn:node:<root>:<slug>:<loc…>) in one step. A
		// single-colon `-m acme.com:kb` and the legacy `acme.com::kb` both
		// normalize here.
		if _, _, ok := MemoryParts(memory); ok {
			nodeURN := NodeURN(memory, loc)
			if nodeURN == "" {
				return "", exitcode.Newf(exitcode.Usage,
					"the node loc is not valid (the value given is not shown) — each colon-separated segment must be %s", slugRule)
			}
			return ResolveNodeURN(cmd, client, nodeURN)
		}
		// A COMPOUND app-mem memory (<org>::<agent>:app-mem:<slug>) carries its own
		// colons, so it can't be expressed as a fixed-arity flat v2 node URN. Join
		// it into the legacy <memory>::<loc> form — already "::"-separated — which
		// ResolveNodeURN prefixes and the server still resolves (accepted forever,
		// #239). This preserves `-m <compound-memory> <bare-loc>` for those.
		ref = memory + "::" + loc
	}
	return ResolveNodeURN(cmd, client, ref)
}

// ComposesWithMemory reports whether ResolveNodeRef would compose ref with the -m memory: a bare
// loc does; a node ID, a qualified ref and an event code URN name their own node, so -m is not used for
// them. A command that resolves several refs against one -m uses it to read a memory ID only when
// some ref needs it (cli#3000).
func ComposesWithMemory(ref string) bool {
	return !IsEventCodeRef(ref) && !IsNodeID(ref) && !IsQualifiedNodeRef(ref)
}

// ResolveMemoryRefForNodes turns a memory ID given to -m into the memory's URN, so a bare node loc
// can be composed against it (cli#3000; Xabat's ruling: resolve-ID). It rides the memory read every
// other -m command uses, so an ID resolves to exactly what the caller can already read by URN and
// the CLI gains no new way to learn whether a memory exists:
//
//   - not an ID (a URN, <org>:<slug>, <org>::<slug>, a compound app-mem memory): returned as given,
//     no request is sent, and it composes exactly as before;
//   - an ID the caller can read: the memory's own URN;
//   - an ID that reads as nothing (missing, foreign and forbidden answer alike, null): returned
//     as given, so the caller meets today's plain refusal and the node is never asked for;
//   - a transport or server fault on the read: that fault's own error (api.MapError), not the
//     refusal, so an outage is not reported as a bad reference.
//
// A caller with several refs calls it once and passes the result on, so the memory is read once.
func ResolveMemoryRefForNodes(cmd *cobra.Command, client graphql.Client, memory string) (string, error) {
	memory = strings.TrimSpace(memory)
	if !IsBareID(memory) {
		return memory, nil
	}
	resp, err := gen.GetMemory(cmd.Context(), client, memory)
	if err != nil {
		return "", api.MapError(err)
	}
	if resp == nil || resp.Memory == nil || strings.TrimSpace(resp.Memory.Urn) == "" {
		return memory, nil
	}
	return CanonicalMemoryRef(resp.Memory.Urn), nil
}

// IsEventCodeRef reports whether ref is spelled as an event code URN —
// hrn:eventcode:<root>:<agent-slug>:<code>, the register entry's second address
// (hadron-server#2610, renamed from hrn:action by #3669). Only the spelling is
// tested: whether it names anything is the server's answer, so a malformed leaf
// and a missing entry stay indistinguishable to the caller (#1138 acceptance 2).
//
// The retired hrn:action spelling is deliberately NOT an event code ref
// (ruling 0251, cor:urn:010:01, cli#3255): it is sent as typed and gets the
// server's answer, never a rewrite. hrn:action now names a grant action.
func IsEventCodeRef(ref string) bool {
	ref = strings.ToLower(strings.TrimSpace(ref))
	return strings.HasPrefix(ref, "hrn:eventcode:") || strings.HasPrefix(ref, "urn:eventcode:")
}

// BatchNodeRef canonicalizes a node reference for a server op that resolves a
// PK-or-URN itself, WITHOUT the resolveUrn round trip ResolveNodeRef costs —
// today nodeBatch(refs:), which accepts both since hadron-server#813. It takes
// the same inputs ResolveNodeRef does (a fully-qualified URN, or a bare loc
// with -m/--memory) and applies the same composition (a qualified ref is never
// composed), but returns the ref to
// send instead of an id. That is what makes a batch of URNs ONE call rather
// than N resolves plus a batch.
//
// It rejects locally what the server would reject loudly: the server errors on
// a malformed / unqualified ref rather than listing it as unavailable, and one
// mistyped ref must not cost the other nineteen their read. Callers map the
// returned Usage error onto their own unavailable list.
func BatchNodeRef(memory, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	// Same as ResolveNodeRef: an id is unambiguous, so -m can't turn it into a loc.
	if IsNodeID(ref) {
		return ref, nil
	}
	// Same as ResolveNodeRef: a qualified ref names its own memory, so -m is
	// not applied to it (hadron-cli#2300).
	if IsQualifiedNodeRef(ref) {
		memory = ""
	}
	if memory = strings.TrimSpace(memory); memory != "" {
		if ref == "" {
			return "", exitcode.Newf(exitcode.Usage, "a bare node loc is required with -m/--memory hrn:mem:<root>:<slug>")
		}
		// Mirrors ResolveNodeRef: a simple <org>::<slug> memory + a bare loc
		// composes a canonical flat v2 node URN; a COMPOUND app-mem memory
		// carries its own colons and joins into the legacy <memory>::<loc>
		// form instead (still accepted forever, #239).
		if _, _, ok := MemoryParts(memory); ok {
			nodeURN := NodeURN(memory, ref)
			if nodeURN == "" {
				return "", exitcode.Newf(exitcode.Usage,
					"the node loc is not valid (the value given is not shown) — each colon-separated segment must be %s", slugRule)
			}
			return nodeURN, nil
		}
		ref = memory + "::" + ref
	}
	if urnlib.HasSchemePrefix(ref) {
		// Validate rather than pass through. A prefixed ref used to go out
		// unchecked, so a wrong-kind URN like "hrn:mem:acme.com:kb" reached the
		// server and failed the WHOLE nodeBatch(refs:) call with a generic
		// BAD_USER_INPUT — taking every valid ref in the batch down with it.
		// AssertFullyQualifiedUrn catches it here, precisely and locally
		// (review on #305).
		//
		// It validates only; the ref is NOT rewritten. Collapsing spellings to
		// one canonical form would flatten a COMPOUND app-mem memory
		// (<org>::<agent>:app-mem:<slug>), whose "::" is the only thing marking
		// where the memory ends and the loc begins.
		if urnlib.AssertFullyQualifiedUrn(ref, "node") != nil {
			return "", exitcode.Newf(exitcode.Usage,
				"the node reference is not a fully-qualified node URN (the value given is not shown) — expected hrn:node:<root>:<slug>:<loc>")
		}
		return ref, nil
	}
	// Same client-side grammar gate as ResolveNodeURN, so `node get <ref>` and
	// `node get <ref> <ref>` accept exactly the same refs. (A bare id was
	// already returned above, before -m composition.)
	if strings.Count(ref, "::") < 2 || urnlib.AssertFullyQualifiedUrn(ref, "node") != nil {
		return "", exitcode.Newf(exitcode.Usage,
			"the node reference is not a fully-qualified node URN (the value given is not shown) — expected hrn:node:<root>:<slug>:<loc> (e.g. hrn:node:hadronmemory.com:dev:start-here), or pass -m hrn:mem:<root>:<slug> with a bare loc")
	}
	return "hrn:node:" + ref, nil
}

// CanonicalNodeRef canonicalizes a node reference for a server op that itself
// accepts an ID or a URN (spec 007 dispatch) — e.g. the object store's
// object(ref:)/updateObject/deleteObject, which forward ref to node(ref:). A
// scheme-prefixed URN passes through, a bare/legacy fully-qualified node URN
// (<org>::<memory>::<loc>) gets the canonical hrn:node: prefix, and a raw id (or
// any unrecognized shape) is left for the server to resolve. Unlike
// ResolveNodeURN it does NOT round-trip through resolveUrn, so a raw object id
// works without a lookup and without being rejected as "not a URN".
func CanonicalNodeRef(ref string) string {
	ref = strings.TrimSpace(ref)
	if urnlib.HasSchemePrefix(ref) {
		return ref
	}
	if strings.Count(ref, "::") >= 2 && urnlib.AssertFullyQualifiedUrn(ref, "node") == nil {
		return "hrn:node:" + ref
	}
	return ref // raw id or an unrecognized shape — let the server decide
}

// ResolveNodeURN turns a fully-qualified node URN into a node ID via
// Query.resolveUrn. Bare locs are rejected client-side with a usage
// error: node references always name the memory (same-loc collisions
// across memories made anything less ambiguous). A URN that resolves
// to a different entity kind is a usage error too.
func ResolveNodeURN(cmd *cobra.Command, client graphql.Client, ref string) (string, error) {
	urn := strings.TrimSpace(ref)
	// A bare node id addresses the node directly. resolveUrn would return null
	// for it, so return it as the id rather than round-tripping — the same
	// shape as resolveMemoryID's raw-id fast path. Kind isn't verified (that
	// would need the round-trip resolveUrn can't serve); a wrong-kind id fails
	// cleanly at the caller's own read.
	if IsNodeID(urn) {
		return urn, nil
	}
	// Accept either scheme prefix: hrn: is canonical (issue #239), urn: is
	// legacy-but-accepted-forever. A prefixed URN passes through verbatim
	// (the server accepts both); a bare ref gets the canonical hrn:node:.
	if !urnlib.HasSchemePrefix(urn) {
		// A full node URN is <org>::<memory>::<loc> — TWO double-colon separators
		// (org::memory, memory::loc). Counting single colons wouldn't enforce the
		// grammar: a single-colon ref whose loc has its own colons
		// (acme.com:kb:services:secureid:x) has ≥4 colons yet zero `::`, so it must
		// be rejected as the ambiguous form it is, not passed to the server.
		if strings.Count(urn, "::") < 2 || urnlib.AssertFullyQualifiedUrn(urn, "node") != nil {
			return "", exitcode.Newf(exitcode.Usage,
				"the node reference is not a fully-qualified node URN (the value given is not shown) — expected hrn:node:<root>:<slug>:<loc> (e.g. hrn:node:hadronmemory.com:dev:start-here), or pass -m hrn:mem:<root>:<slug> with a bare loc")
		}
		urn = "hrn:node:" + urn
	}
	resp, err := gen.ResolveUrn(cmd.Context(), client, urn)
	if err != nil {
		return "", api.MapError(err)
	}
	if resp.ResolveUrn == nil {
		// resolveUrn returns null for a well-formed URN that names nothing —
		// point at the canonical grammar so a spelling slip isn't read as a
		// genuinely-absent node (#138).
		if IsEventCodeRef(ref) {
			// One answer for foreign, missing and malformed alike: the server
			// returns null for all three and the CLI adds no parse error of its own.
			return "", exitcode.Newf(exitcode.NotFound,
				"node not found (the reference given is not shown) — verify it exists; the URN forms are hrn:node:<root>:<slug>:<loc> and hrn:eventcode:<root>:<agent-slug>:<code>")
		}
		return "", exitcode.Newf(exitcode.NotFound,
			"node not found (the reference given is not shown) — verify it exists; the URN form is hrn:node:<root>:<slug>:<loc>")
	}
	// An event code URN resolves to the register entry's own node id (#1138,
	// #3255). Kind "action" is a grant action now, not a node.
	if resp.ResolveUrn.Kind != "node" && resp.ResolveUrn.Kind != "eventcode" {
		return "", exitcode.Newf(exitcode.Usage, "the reference given resolves to a %s, not a node (the reference is not shown)", resp.ResolveUrn.Kind)
	}
	return resp.ResolveUrn.Id, nil
}
