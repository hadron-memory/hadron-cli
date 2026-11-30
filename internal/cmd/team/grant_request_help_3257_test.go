package team

import (
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
)

// cli#3257: grantRequestHelp renders on every grant-signing page, but only
// 'hadron team grant request' prints the grant itself, and since cli#1846 that
// print is the workerGrantNames fields with state among them (sixteen since
// cli#3377 added requestedByAgentId). The shared const therefore says only what
// is true of every page that renders it: it must not claim "prints no grant
// state label" anywhere, and the load-bearing "never signs and never activates"
// sentence (cor:acl:140:07, cor:dmo:130:02) must stay everywhere.
//
// The request page's field count is pinned DERIVED from workerGrantNames, not
// as a literal: the count drifted once already (fifteen -> sixteen, cli#3377
// grew the slice in another file and no check red), so the pin must fail the
// moment the slice and the prose disagree again.
var grantFieldCountWords = map[int]string{
	13: "thirteen", 14: "fourteen", 15: "fifteen", 16: "sixteen", 17: "seventeen",
	18: "eighteen", 19: "nineteen", 20: "twenty",
}

// grantFieldCountWord fails the test loudly when workerGrantNames reaches a
// count the map does not carry: extend the map and the prose sentence in
// grant_request.go together (a loud refusal, never a silent wrong count).
func grantFieldCountWord(t *testing.T) string {
	t.Helper()
	word, ok := grantFieldCountWords[len(workerGrantNames)]
	if !ok {
		t.Fatalf("workerGrantNames has %d fields; grantFieldCountWords carries no word for it. Extend the map and the \"... fields\" sentence in grant_request.go together.", len(workerGrantNames))
	}
	return word
}

func grantRequestHelpPages(t *testing.T) map[string]string {
	t.Helper()
	group := newCmdTeamGrantSigningRequest(cmdutil.NewFactory())
	get, _, err := group.Find([]string{"get"})
	if err != nil {
		t.Fatal(err)
	}
	// Find can resolve the group itself with a nil error when the leaf name
	// does not match; naming the leaf proves get/withdraw were really found.
	if get.Name() != "get" {
		t.Fatalf("group.Find resolved %q, not the get verb", get.Name())
	}
	withdraw, _, err := group.Find([]string{"withdraw"})
	if err != nil {
		t.Fatal(err)
	}
	if withdraw.Name() != "withdraw" {
		t.Fatalf("group.Find resolved %q, not the withdraw verb", withdraw.Name())
	}
	return map[string]string{
		"team grant request":                  newCmdTeamGrantRequest(cmdutil.NewFactory()).Long,
		"team grant request-signature":        newCmdTeamGrantRequestSignature(cmdutil.NewFactory()).Long,
		"team grant signing-request":          group.Long,
		"team grant signing-request get":      get.Long,
		"team grant signing-request withdraw": withdraw.Long,
	}
}

func TestGrantRequestHelpDropsTheStateLabelClaim3257(t *testing.T) {
	count := grantFieldCountWord(t)
	for name, long := range grantRequestHelpPages(t) {
		if strings.Contains(normalizedHelp(long), "grant state label") {
			t.Errorf("%s --help still claims it prints no grant state label, but 'hadron team grant request' prints state among its %s fields:\n%s", name, count, long)
		}
	}
}

func TestGrantRequestHelpKeepsTheNeverSignsNeverActivatesSentence3257(t *testing.T) {
	// Positive control for the absence pin above: if these pages' Long text
	// went missing, the absence assertion would pass vacuously.
	for name, long := range grantRequestHelpPages(t) {
		if !strings.Contains(normalizedHelp(long), "never signs and never activates a grant") {
			t.Errorf("%s --help lost the never-signs-never-activates sentence:\n%s", name, long)
		}
	}
}

func TestGrantRequestHelpStillSaysWhatTheRequestPrints3257(t *testing.T) {
	// The count is derived from workerGrantNames (F1, review of PR #3412):
	// the pin must red when the slice and the prose disagree, in either
	// direction, instead of certifying a literal that drifts.
	word := grantFieldCountWord(t) + " fields"
	long := newCmdTeamGrantRequest(cmdutil.NewFactory()).Long
	if !strings.Contains(normalizedHelp(long), word) {
		t.Errorf("'hadron team grant request' --help does not say the grant prints in its %s (workerGrantNames has %d):\n%s", word, len(workerGrantNames), long)
	}
}

func TestGrantRequestHelpHasNoConflictMarkers3257(t *testing.T) {
	// F2, carry-2 review of PR #3412: CI, the inventory check and the content
	// pins were all green while a committed ">>>>>>> origin/main" line rendered
	// in --help — nothing automated looked for marker words. No help page may
	// contain one.
	for name, long := range grantRequestHelpPages(t) {
		for i, line := range strings.Split(long, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "<<<<<<<") || strings.HasPrefix(trimmed, ">>>>>>>") || trimmed == "=======" {
				t.Errorf("%s --help line %d is a conflict marker %q:\n%s", name, i+1, trimmed, long)
			}
		}
	}
}

func TestGrantRequestHelpSharedConstRendersOnEveryPage3257(t *testing.T) {
	// F3, review of PR #3412: the pins must show what every page that composes
	// the const says, not only the request page. Each page's Long must contain
	// the shared const's text (normalized), which is what "in its place" is:
	// the same shared wording on all five pages.
	shared := normalizedHelp(grantRequestHelp)
	if shared == "" {
		t.Fatal("grantRequestHelp is empty; the containment pin below would pass vacuously")
	}
	for name, long := range grantRequestHelpPages(t) {
		if !strings.Contains(normalizedHelp(long), shared) {
			t.Errorf("%s --help does not render the shared grantRequestHelp const (normalized):\n%s", name, long)
		}
	}
}

// normalizedHelp collapses whitespace so a future re-wrap of a paragraph
// cannot turn a content pin into a false red; the fragments above sit inside
// one sentence each.
func normalizedHelp(long string) string {
	return strings.Join(strings.Fields(long), " ")
}
