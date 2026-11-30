package cmd

import (
	"strings"
	"testing"
)

// cli#3259: `hadron auth grants` prints the server's `allows`, which judges the grant's own record only (hadron-server
// grants/live.ts); the secret actions judge the issuer's authority again at each use (cor:acl:140:04 R4), so a grant
// listed with allows true can still be refused. The help says what allows covers and never that it predicts a use.

var authGrantsAllowsFacts3259 = []string{
	"allows is the server's true or false on the grant's own record",
	"signed, not revoked, its holder has not gone, its App is not deleted, it has started, it has not expired or been used up",
	"Some actions, the secret actions among them, check again at each use, so a use can still be refused while allows is true",
}

// The sentence the issue names: read as "a use will succeed".
const authGrantsAllowsStale3259 = "allows its action right now"

func flat3259(s string) string { return strings.Join(strings.Fields(s), " ") }

func TestAuthGrantsHelpSaysWhatAllowsCovers3259(t *testing.T) {
	f, _ := testFactory(t)
	c, _, err := NewRootCmd(f).Find([]string{"auth", "grants"})
	if err != nil || c.Name() != "grants" {
		t.Fatalf("find auth grants: %v", err)
	}
	long := flat3259(c.Long)
	for _, s := range authGrantsAllowsFacts3259 {
		if !strings.Contains(long, s) {
			t.Errorf("auth grants help lacks %q", s)
		}
	}
	if strings.Contains(long, authGrantsAllowsStale3259) {
		t.Errorf("auth grants help still says %q", authGrantsAllowsStale3259)
	}
}

// The agentic-usage entry for auth grants carries the same gloss, inside its own entry (not borrowed from team grant's).
func TestAuthGrantsAgenticUsageSaysWhatAllowsCovers3259(t *testing.T) {
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"agentic-usage"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	doc := out.String()
	start := strings.Index(doc, "hadron auth grants [--limit N]")
	end := strings.Index(doc, "hadron auth passkey list")
	if start < 0 || end < start {
		t.Fatalf("auth grants entry not found (start %d, end %d)", start, end)
	}
	entry := flat3259(doc[start:end])
	for _, s := range authGrantsAllowsFacts3259 {
		if !strings.Contains(entry, s) {
			t.Errorf("agentic-usage auth grants entry lacks %q", s)
		}
	}
	if strings.Contains(entry, authGrantsAllowsStale3259) {
		t.Errorf("agentic-usage auth grants entry still says %q", authGrantsAllowsStale3259)
	}
}
