package cmdutil

import (
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// Every spelling the CLI accepts lands on the wire as the canonical v2 URN —
// emit v2, accept everything (#239/#697) — and a PK passes through untouched.
func TestCanonicalAppRefAcceptsEverySpelling(t *testing.T) {
	const cuid, hex = "capp100000000000000000000", "019f01ebcafef00dcafe019f01ebcafe"
	cases := map[string]string{
		"acme.com:dev-app":          "hrn:app:acme.com:dev-app", // short form
		"acme.com::dev-app":         "hrn:app:acme.com:dev-app", // legacy separator
		"hrn:app:acme.com:dev-app":  "hrn:app:acme.com:dev-app", // already canonical
		"hrn:app:acme.com::dev-app": "hrn:app:acme.com:dev-app", // v1 URN
		"urn:app:acme.com::dev-app": "hrn:app:acme.com:dev-app", // legacy scheme
		"  acme.com:dev-app  ":      "hrn:app:acme.com:dev-app", // trimmed
		"holger:flow-lab":           "hrn:app:holger:flow-lab",  // a user-handle root
		cuid:                        cuid,                       // Prisma cuid PK
		hex:                         hex,                        // UUIDv7-hex PK
		"":                          "",                         // absent: the caller's call
	}
	for in, want := range cases {
		got, err := CanonicalAppRef("--app", in)
		if err != nil {
			t.Errorf("CanonicalAppRef(%q) errored: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("CanonicalAppRef(%q) = %q, want %q", in, got, want)
		}
	}
}

// Anything the server would refuse as "not fully qualified" is refused HERE,
// as a usage error that names the flag and the v2 forms — never the server's
// wording (#540). The bare-slug case gets the "not org-qualified" reading; the
// others say the ref does not name an App. Both list the same forms.
func TestCanonicalAppRefRefusesWhatTheServerWould(t *testing.T) {
	refused := []string{
		"hadron-dev-team",            // the #540 shape: a bare slug, no org
		"app1",                       // slug-shaped, not a PK
		"acme.com:a:b",               // three atoms — a node, not an App
		"acme.com:::dev-app",         // malformed separator
		"acme.com:",                  // empty atom
		":dev-app",                   // empty root
		"hrn:app:",                   // prefix and nothing else
		"hrn:app:acme.com",           // one atom under the prefix
		"hrn:worker:acme.com:t:iris", // a URN of another type
		"hrn:mem:acme.com:kb",        // …including one with two atoms
		"acme.com:dev app",           // charset
	}
	for _, in := range refused {
		got, err := CanonicalAppRef("--app", in)
		if err == nil {
			t.Errorf("CanonicalAppRef(%q) = %q, want a refusal", in, got)
			continue
		}
		if code := exitcode.FromError(err); code != exitcode.Usage {
			t.Errorf("CanonicalAppRef(%q) exit = %d, want Usage", in, code)
		}
		msg := err.Error()
		for _, want := range []string{"--app ", "hrn:app:<root>:<slug>", "<root>:<slug>", "an App id"} {
			if !strings.Contains(msg, want) {
				t.Errorf("CanonicalAppRef(%q) message lacks %q:\n%s", in, want, msg)
			}
		}
		// The message must not teach the retired grammar, name a GraphQL
		// field, or carry a wire-location prefix — the four #540 defects.
		// The value is never echoed (cli#2876), so the whole message is advice.
		if strings.Contains(msg, `"`+in+`"`) {
			t.Errorf("CanonicalAppRef(%q) echoes the value:\n%s", in, msg)
		}
		for _, banned := range []string{"::", "workers", "input:", "a app"} {
			if strings.Contains(msg, banned) {
				t.Errorf("CanonicalAppRef(%q) message carries %q:\n%s", in, banned, msg)
			}
		}
	}
	if _, err := CanonicalAppRef("--app", "hadron-dev-team"); err == nil || !strings.Contains(err.Error(), "not org-qualified") {
		t.Errorf("a bare slug should be told it lacks its org, got %v", err)
	}
	if _, err := CanonicalAppRef("--app", "acme.com:a:b"); err == nil || strings.Contains(err.Error(), "not org-qualified") {
		t.Errorf("a three-atom ref IS org-qualified; it just is not an App: %v", err)
	}
}

// cli#3636 (cor:urn:010:02, urn-lib-go#36): a complete App URN followed by
// @<instance> names an App on another Hadron server. CanonicalAppRef refuses it
// client side with cli#3615's one shared sentence and exit 2, never the generic
// "does not name an App" refusal and never the value itself (cli#2876).
//
// The instance is a DOTTED hostname: urn-lib-go's federation rule, so a
// dotless "@other" stays the input's original refusal (see below).
func TestCanonicalAppRefRefusesFederatedRefs3636(t *testing.T) {
	for _, in := range []string{
		"hrn:app:zeta.org:blue-app@far.example",   // v2, the canonical spelling
		"hrn:app:zeta.org::blue-app@far.example",  // v1 separator, still accepted on input
		"urn:app:zeta.org:blue-app@far.example",   // legacy scheme
		" hrn:app:zeta.org:blue-app@far.example ", // trimmed like every other ref
	} {
		got, err := CanonicalAppRef("--app", in)
		if err == nil {
			t.Errorf("CanonicalAppRef(%q) = %q, want the federation refusal", in, got)
			continue
		}
		if code := exitcode.FromError(err); code != exitcode.Usage {
			t.Errorf("CanonicalAppRef(%q) exit = %d, want Usage", in, code)
		}
		msg := err.Error()
		if !strings.Contains(msg, api.FederatedRefsNotSupported) {
			t.Errorf("CanonicalAppRef(%q) lacks cli#3615's text:\n%s", in, msg)
		}
		if !strings.Contains(msg, "--app") {
			t.Errorf("CanonicalAppRef(%q) does not name the flag:\n%s", in, msg)
		}
		for _, leak := range []string{"far.example", "blue-app", "zeta.org"} {
			if strings.Contains(msg, leak) {
				t.Errorf("CanonicalAppRef(%q) echoes %q (cli#2876):\n%s", in, leak, msg)
			}
		}
	}
}

// Only a complete URN plus a hostname is federated. A dotless suffix, or one on
// something that is not an App URN, keeps the refusal it had before the bump.
func TestCanonicalAppRefFederationNeedsACompleteAppURN3636(t *testing.T) {
	for _, in := range []string{
		"hrn:app:zeta.org:blue-app@other", // dotless: not an instance
		"hrn:app:zeta.org:blue-app#data",  // refused for another reason, its suffix trimmed off would leave an App
		"hrn:app:zeta.org@far.example",    // one atom: not a complete App URN
		"hrn:mem:zeta.org:kb@far.example", // a federated ref of another type
		"zeta.org:blue-app@far.example",   // the short form is not a URN
	} {
		_, err := CanonicalAppRef("--app", in)
		if err == nil {
			t.Errorf("CanonicalAppRef(%q) accepted", in)
			continue
		}
		if strings.Contains(err.Error(), api.FederatedRefsNotSupported) {
			t.Errorf("CanonicalAppRef(%q) took the federation refusal:\n%s", in, err)
		}
		if !strings.Contains(err.Error(), "hrn:app:<root>:<slug>") {
			t.Errorf("CanonicalAppRef(%q) lost the accepted forms:\n%s", in, err)
		}
	}
}

// `what` is whatever the caller's surface is called — the message must read
// as being about the argument the user typed, not about a GraphQL field.
// A value that was SUPPLIED but is blank (an unset shell variable arriving as
// whitespace) is a mistake, not an absent context — refuse it, so the gated
// call sites that test `!= ""` before calling cannot pass a blank ref to the
// server (#540 codex P2). A genuinely-absent raw-empty ref stays the
// no-error empty result the caller decides on.
func TestCanonicalAppRefRefusesSuppliedBlankButNotAbsent(t *testing.T) {
	for _, blank := range []string{" ", "   ", "\t", "\n"} {
		got, err := CanonicalAppRef("--app", blank)
		if err == nil {
			t.Errorf("CanonicalAppRef(%q) = %q, want a refusal for a supplied-blank value", blank, got)
			continue
		}
		if code := exitcode.FromError(err); code != exitcode.Usage {
			t.Errorf("CanonicalAppRef(%q) exit = %d, want Usage", blank, code)
		}
	}
	// Raw empty — the caller supplied nothing — is NOT an error.
	if got, err := CanonicalAppRef("--app", ""); err != nil || got != "" {
		t.Errorf("CanonicalAppRef(\"\") = %q, %v; want \"\", nil (absent)", got, err)
	}
}

func TestCanonicalAppRefNamesTheSource(t *testing.T) {
	for _, what := range []string{"--install-into", "<app-ref>", "the configured App context"} {
		_, err := CanonicalAppRef(what, "dev-team")
		if err == nil || !strings.HasPrefix(err.Error(), what+" ") || strings.Contains(err.Error(), "dev-team") {
			t.Errorf("CanonicalAppRef(%q, …) = %v, want it to lead with the source and not echo the value (cli#2876)", what, err)
		}
	}
}

func TestIsAppID(t *testing.T) {
	for in, want := range map[string]bool{
		"capp100000000000000000000":        true,  // cuid: c + 24
		"019f01ebcafef00dcafe019f01ebcafe": true,  // 32 hex
		"capp10000000000000000000":         false, // cuid one short
		"Capp100000000000000000000":        false, // cuid is lowercase
		"019F01EBCAFEF00DCAFE019F01EBCAFE": false, // hex is lowercase
		"app1":                             false,
		"hadron-dev-team":                  false,
		"acme.com:dev-app":                 false,
	} {
		if got := IsAppID(in); got != want {
			t.Errorf("IsAppID(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestAppParts(t *testing.T) {
	type parts struct {
		root, slug string
		ok         bool
	}
	cases := map[string]parts{
		"acme.com:dev-app":          {"acme.com", "dev-app", true},
		"acme.com::dev-app":         {"acme.com", "dev-app", true},
		"hrn:app:acme.com:dev-app":  {"acme.com", "dev-app", true},
		"urn:app:acme.com::dev-app": {"acme.com", "dev-app", true},
		"capp100000000000000000000": {"", "", false}, // a PK has no atoms
		"dev-app":                   {"", "", false},
		"acme.com:a:b":              {"", "", false},
		"hrn:mem:acme.com:kb":       {"", "", false}, // not an App URN
		"":                          {"", "", false},
	}
	for in, want := range cases {
		root, slug, ok := AppParts(in)
		if got := (parts{root, slug, ok}); got != want {
			t.Errorf("AppParts(%q) = %+v, want %+v", in, got, want)
		}
	}
}
