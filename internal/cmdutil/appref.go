package cmdutil

import (
	"errors"
	"regexp"
	"strings"

	urn "github.com/hadron-memory/urn-lib-go"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

const appPrefix = "hrn:app:"

// The two PK shapes hadron-server mints, as its entity-ref dispatcher tells
// them apart (spec 007, src/lib/entityRef/shape.ts `isId`): a Prisma cuid —
// 25 chars, c-led lowercase alphanumeric — or a 32-char lowercase hex UUIDv7.
var (
	reAppIDCuid = regexp.MustCompile(`^c[a-z0-9]{24}$`)
	reAppIDHex  = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// IsAppID reports whether ref is an App PK rather than a URN. The server
// dispatches on exactly these two shapes and treats EVERYTHING else as a URN
// that must be fully qualified — so a colon-less slug ("dev-team") is not an
// id here either, and forwarding it would only buy the server's refusal, in
// the server's words (#540).
//
// Unlike IsNodeID this admits the cuid shape. noderef.go refuses it because a
// cuid is indistinguishable from an ordinary loc; nothing loc-shaped is ever
// an App ref, so that hazard has no counterpart here.
func IsAppID(ref string) bool {
	ref = strings.TrimSpace(ref)
	return reAppIDCuid.MatchString(ref) || reAppIDHex.MatchString(ref)
}

// AppParts decomposes an App reference into its grammar-v2 (root, slug)
// atoms. It accepts every spelling the CLI advertises — a bare "root:slug" or
// legacy "root::slug", or an hrn:app:/urn:app: URN in either separator — and
// normalizes the separator either way. ok is false for an id (no separator),
// a URN of another type (hrn:worker:…), or a malformed multi-part ref.
func AppParts(ref string) (root, slug string, ok bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", "", false
	}
	body := ref
	if normalized := urn.NormalizeScheme(ref); strings.HasPrefix(normalized, appPrefix) {
		body = strings.TrimPrefix(normalized, appPrefix)
	} else if urn.HasSchemePrefix(ref) {
		return "", "", false // a non-App URN: not ours to split
	}
	return pairAtoms(body)
}

// appRefForms is the one place the accepted App spellings are spelled out for
// a reader, so the two refusals below cannot drift apart — and it names ONLY
// grammar v2. The legacy `::` separator stays accepted (#239) but is never
// advertised: an error message is read at the moment someone decides what to
// type, and it is the most-copied text in a CLI (#540).
const appRefForms = "hrn:app:<root>:<slug> (canonical, e.g. hrn:app:acme.com:dev-app), the <root>:<slug> short form, or an App id"

// CanonicalAppRef validates an App reference client-side and normalizes it to
// the canonical grammar-v2 URN hrn:app:<root>:<slug> — the App counterpart of
// CanonicalMemoryRef, with one difference: an unrecognized shape is REFUSED as
// a usage error rather than passed through for the server to reject.
//
// The server's refusal is the wrong one to relay (#540): it describes the ref
// in the server's terms rather than naming the flag the caller typed, and its
// hint teaches the retired `::` grammar. Checking the shape here costs no round
// trip and lets the message say what the caller can act on. `what` names the
// source for that message — "--app", "--install-into", "<app-ref>".
//
// One of #540's three reasons has since been fixed elsewhere and is deliberately
// NOT listed above: the refusal used to arrive wrapped in genqlient's
// `input:3: <field> ` location prefix, and #566 removed that for every server
// error. The remaining two are the load-bearing ones and neither depends on it —
// a message that names `--app` beats one that names a GraphQL argument however
// cleanly the latter is rendered, and the `::` hint is the server's wording, not
// its packaging. Said explicitly because a reader who checks the old rationale
// against today's output would find a third of it untrue and reasonably wonder
// whether this whole function still earns its place. It does.
//
// An id passes through verbatim (the server dispatches PKs); an empty ref
// returns "" with no error, since whether an App is REQUIRED is the caller's
// question, not this function's.
// `what` names the flag or the source of the value ("--app", "the configured App
// context") and must never contain user input: a refusal never echoes `ref` (cli#2876).
func CanonicalAppRef(what, ref string) (string, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		// Genuinely absent (a caller passing an unset flag or an empty config
		// value) is the caller's question, not ours — return the empty,
		// no-error result. But a value that was SUPPLIED and is blank
		// (`--app "  "`, an unset shell variable) is a mistake: the gated
		// call sites (ticket mint, node import, connection, memory attach)
		// test `!= ""` before calling, so a whitespace value passes their
		// guard and, without this, trims to "" here and rides to the server
		// as the blank ref this whole change exists to stop (#540 codex P2).
		if ref != "" {
			return "", exitcode.Newf(exitcode.Usage,
				"%s was given a blank value — name the App as %s", what, appRefForms)
		}
		return "", nil
	}
	ref = trimmed
	if IsAppID(ref) {
		return ref, nil
	}
	if root, slug, ok := AppParts(ref); ok {
		if u, err := urn.ComposeUrnV2("app", root, slug); err == nil {
			return u, nil
		}
	}
	// A complete App URN followed by @<instance> names an App on another Hadron
	// server (cor:urn:010:02). urn-lib-go judges it (urn-lib-go#36: the suffix
	// must be a dotted hostname and the text before it a URN the parser accepts),
	// and the refusal is cli#3615's one sentence, the words the server's
	// FEDERATION_NOT_SUPPORTED gets, so a caller meets the same text whichever
	// side refused (cli#3636). Only an App URN: a short form is no URN, and a
	// federated ref of another type is still not an App.
	if isFederatedAppURN(ref) {
		return "", exitcode.Newf(exitcode.Usage, "%s: %s", what, api.FederatedRefsNotSupported)
	}
	// The refusals below never echo the value (cli#2876). At flag validation no
	// secret is known to redact, so a token pasted into --app (an easy slip beside
	// --bot-token-file) would print to the terminal, the --json envelope and any CI
	// log. The flag, what is wrong and the accepted forms still make the refusal
	// actionable; the operator has the value in their own command line, or reads a
	// configured one with `hadron config get app`.
	if !strings.Contains(ref, ":") {
		// The #540 shape: a bare slug, which reads as "I forgot the org" —
		// say so, rather than only listing forms it does not match.
		return "", exitcode.Newf(exitcode.Usage,
			"%s is not org-qualified (the value given is not shown) — name the App as %s", what, appRefForms)
	}
	return "", exitcode.Newf(exitcode.Usage,
		"%s does not name an App (the value given is not shown) — expected %s", what, appRefForms)
}

// isFederatedAppURN reports whether ref is an App URN (hrn:app:/urn:app:, either
// separator) that urn-lib-go refuses as federation-not-supported AND whose text
// before the suffix CanonicalAppRef itself accepts as an App. The second test is
// ours: the library's v1 grammar parses a one-atom hrn:app:<root>, which names
// no App here, so "@<instance>" on it is not a federated App ref but the same
// malformed ref it was without the suffix.
func isFederatedAppURN(ref string) bool {
	normalized := urn.NormalizeScheme(ref)
	if !strings.HasPrefix(normalized, appPrefix) {
		return false
	}
	_, err := urn.ParseUrn(normalized)
	var pe *urn.ParseError
	if !errors.As(err, &pe) || pe.Reason != urn.ReasonFederationNotSupported {
		return false
	}
	core := strings.TrimSuffix(normalized, pe.OffendingSegment)
	root, slug, ok := AppParts(core)
	if !ok {
		return false
	}
	_, err = urn.ComposeUrnV2("app", root, slug)
	return err == nil
}
