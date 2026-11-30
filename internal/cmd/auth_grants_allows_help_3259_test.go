package cmd

import (
	"strings"
	"testing"
)

// cli#3259: `hadron auth grants` prints the server's `allows`, which judges the grant's own record only (hadron-server
// src/lib/grants/live.ts grantLiveSql: activated, not revoked, holder not departed, App not deleted, started, not expired,
// not spent, inside its action's use and lifetime limits); the secret actions judge the issuer's authority again at each
// use (cor:acl:140:04 R4), so a grant listed with allows true can still be refused. The help says what allows covers and
// never that it predicts a use.
//
// The gloss runs from glossStart to the end of glossEnd's sentence. Inside it, each pin is one short fact (one condition
// of the server's definition, or the "can still be refused" point), so a rewording of the prose does not fail the test,
// while dropping a condition does; scoping the pins to the gloss keeps a short one ("signed") from matching elsewhere.
const (
	glossStart = "allows is the server's true or false on the grant's own record"
	glossEnd   = "can still be refused while allows is true"
)

var allowsGlossFacts = []string{
	"signed",
	"not revoked",
	"holder has not gone",
	"App is not deleted",
	"started",
	"expired",
	"used up",
	"its action's",
	"does not predict a use",
	"secret actions",
	"check again at each use",
}

// The sentence the issue names: read as "a use will succeed".
const allowsHelpStale = "allows its action right now"

func normalizeSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

func assertAllowsGloss(t *testing.T, where, text string) {
	t.Helper()
	if strings.Contains(text, allowsHelpStale) {
		t.Errorf("%s still says %q", where, allowsHelpStale)
	}
	i := strings.Index(text, glossStart)
	j := strings.Index(text, glossEnd)
	if i < 0 || j < i {
		t.Fatalf("%s lacks the allows gloss (%q ... %q): start %d, end %d", where, glossStart, glossEnd, i, j)
	}
	gloss := text[i : j+len(glossEnd)]
	for _, s := range allowsGlossFacts {
		if !strings.Contains(gloss, s) {
			t.Errorf("%s: the allows gloss lacks %q: %q", where, s, gloss)
		}
	}
}

func TestAuthGrantsHelpSaysWhatAllowsCovers(t *testing.T) {
	f, _ := testFactory(t)
	c, _, err := NewRootCmd(f).Find([]string{"auth", "grants"})
	if err != nil {
		t.Fatalf("find auth grants: %v", err)
	}
	if c.Name() != "grants" {
		t.Fatalf("find auth grants: got command %q", c.Name())
	}
	assertAllowsGloss(t, "auth grants help", normalizeSpace(c.Long))
}

// The agentic-usage entry for auth grants carries the same gloss, inside its own entry: the slice ends at the next line
// that starts a command entry, whatever command that is, so the text is never borrowed from a neighbour.
func TestAuthGrantsAgenticUsageSaysWhatAllowsCovers(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"agentic-usage"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	doc := out.String()
	start := strings.Index(doc, "\nhadron auth grants [--limit N]")
	if start < 0 {
		t.Fatalf("auth grants entry not found")
	}
	entry := doc[start+1:]
	// The entry ends where the next line starts another entry or closes the code block.
	for _, next := range []string{"\nhadron ", "\n```"} {
		if k := strings.Index(entry, next); k >= 0 {
			entry = entry[:k]
		}
	}
	assertAllowsGloss(t, "agentic-usage auth grants entry", normalizeSpace(entry))
}
