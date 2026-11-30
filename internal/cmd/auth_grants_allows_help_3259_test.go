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
// The gloss runs from allowsGlossStart to the end of the first allowsGlossEnd after it. Inside it, each pin is one short
// phrase (one condition of the server's definition, with its "not", or the "can still be refused" point), so a rewording
// of the prose does not fail the test, while dropping a condition or its negation does; scoping the pins to the gloss
// keeps a short one ("is signed") from matching elsewhere.
const (
	allowsGlossStart = "allows is the server's true or false on the grant's own record"
	allowsGlossEnd   = "can still be refused while allows is true"
)

var allowsGlossFacts = []string{
	"is signed",
	"not revoked",
	"holder has not gone",
	"App is not deleted",
	"has started",
	"has not expired",
	"been used up",
	"by its own limits or its action's",
	"does not predict a use",
	"secret actions",
	"check again at each use",
}

// The sentence the issue names: read as "a use will succeed".
const allowsHelpStale = "allows its action right now"

func allowsFlatSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

func assertAllowsGloss(t *testing.T, where, text string) {
	t.Helper()
	if strings.Contains(text, allowsHelpStale) {
		t.Errorf("%s still says %q", where, allowsHelpStale)
	}
	i := strings.Index(text, allowsGlossStart)
	if i < 0 {
		t.Fatalf("%s lacks the start of the allows gloss %q", where, allowsGlossStart)
	}
	j := strings.Index(text[i:], allowsGlossEnd)
	if j < 0 {
		t.Fatalf("%s: no %q after the start of the allows gloss", where, allowsGlossEnd)
	}
	gloss := text[i : i+j+len(allowsGlossEnd)]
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
	assertAllowsGloss(t, "auth grants help", allowsFlatSpace(c.Long))
}

// The agentic-usage entry for auth grants carries the same gloss, inside its own entry. In agentic-usage.md an entry is
// a column-0 line and the indented lines under it; anything else at column 0 (the next entry, a "#" note, the code
// fence) starts something else. So the entry ends at the first non-blank line that is not indented, and its text is
// never borrowed from a neighbour, whatever comes next.
func TestAuthGrantsAgenticUsageSaysWhatAllowsCovers(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"agentic-usage"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out.String(), "\n")
	start := -1
	for k, l := range lines {
		if strings.HasPrefix(l, "hadron auth grants [--limit N]") {
			start = k
			break
		}
	}
	if start < 0 {
		t.Fatalf("auth grants entry not found")
	}
	end := start + 1
	for end < len(lines) && (lines[end] == "" || strings.HasPrefix(lines[end], " ")) {
		end++
	}
	entry := strings.Join(lines[start:end], "\n")
	assertAllowsGloss(t, "agentic-usage auth grants entry", allowsFlatSpace(entry))
}
