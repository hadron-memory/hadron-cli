package team

import (
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
)

// cli#3257: grantRequestHelp renders on every grant-signing page, but only
// 'hadron team grant request' prints the grant itself, and since cli#1846 that
// print is the workerGrantNames fields with state among them (sixteen since
// cli#3377 added requestedByAgentId). The
// shared const therefore says only what is true of every page that renders it:
// it must not claim "prints no grant state label" anywhere, and the load-bearing
// "never signs and never activates" sentence (cor:acl:140:07, cor:dmo:130:02)
// must stay everywhere.
func grantRequestHelpPages(t *testing.T) map[string]string {
	t.Helper()
	group := newCmdTeamGrantSigningRequest(cmdutil.NewFactory())
	get, _, err := group.Find([]string{"get"})
	if err != nil {
		t.Fatal(err)
	}
	withdraw, _, err := group.Find([]string{"withdraw"})
	if err != nil {
		t.Fatal(err)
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
	for name, long := range grantRequestHelpPages(t) {
		if strings.Contains(normalizedHelp(long), "grant state label") {
			t.Errorf("%s --help still claims it prints no grant state label, but 'hadron team grant request' prints state among its fifteen fields:\n%s", name, long)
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
	long := newCmdTeamGrantRequest(cmdutil.NewFactory()).Long
	if !strings.Contains(normalizedHelp(long), "sixteen fields") {
		t.Errorf("'hadron team grant request' --help no longer says what it prints:\n%s", long)
	}
}

// normalizedHelp collapses whitespace so a future re-wrap of a paragraph
// cannot turn a content pin into a false red; the fragments above sit inside
// one sentence each.
func normalizedHelp(long string) string {
	return strings.Join(strings.Fields(long), " ")
}
