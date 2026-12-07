package cmd

import (
	"regexp"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmd/agentic"
)

// cli#3724: `agent clone` and `app install` embed the grant-report outcome in
// --json (cli#3645), so their help and their agentic-usage synopsis lines must
// name grantRequestsStatus and grantRequests, never describe the JSON as just
// the Agent or "the seven-field App receipt".

// synopsisLine is the agentic-usage line that starts with prefix, whitespace-folded.
func synopsisLine(t *testing.T, prefix string) string {
	t.Helper()
	for _, l := range strings.Split(agentic.Doc(), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), prefix) {
			return strings.Join(strings.Fields(l), " ")
		}
	}
	t.Fatalf("agentic-usage.md has no line starting %q", prefix)
	return ""
}

func longHelp(t *testing.T, path ...string) string {
	t.Helper()
	f, _ := testFactory(t)
	c, _, err := NewRootCmd(f).Find(path)
	if err != nil {
		t.Fatalf("find %v: %v", path, err)
	}
	return strings.Join(strings.Fields(c.Long), " ")
}

func TestGrantReportKeysNamedInCloneAndInstallDocs3724(t *testing.T) {
	texts := map[string]string{
		"agent clone --help":         longHelp(t, "agent", "clone"),
		"app install --help":         longHelp(t, "app", "install"),
		"agentic-usage: agent clone": synopsisLine(t, "hadron agent clone "),
		"agentic-usage: app install": synopsisLine(t, "Install also:"),
	}
	for name, text := range texts {
		// Whole words: grantRequests is a prefix of grantRequestsStatus.
		for _, want := range []string{"grantRequestsStatus", "grantRequests"} {
			if !regexp.MustCompile(`\b` + want + `\b`).MatchString(text) {
				t.Errorf("%s must name %q in its --json description:\n%s", name, want, text)
			}
		}
		for _, stale := range []string{
			"--json returns the normal Agent fields.",
			"--json prints the normal Agent DTO (no origin field).",
			"--json retains its seven-field App receipt.",
			"Install JSON stays the seven-field App receipt.",
		} {
			if strings.Contains(text, stale) {
				t.Errorf("%s still describes --json without the grant-report keys: %q", name, stale)
			}
		}
	}
	// The no-Agent UNKNOWN case names the successor's field, not only the legacy one.
	if s := texts["agentic-usage: agent clone"]; strings.Contains(s, "(null/missing `cloneAgent`)") {
		t.Errorf("agent clone synopsis names only the legacy cloneAgent field for the no-Agent case:\n%s", s)
	}
}
