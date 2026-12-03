package cmd

import (
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmd/agentic"
)

// hadron-cli#3605 (cor:agt:060:05): HELP/DOCUMENTATION WORDING ONLY. The
// --open-task-limit help on agent create and agent update, and its agentic-usage
// entry, must say the limit bounds the platform's matcher only and that an
// assigner may still assign directly to a worker that holds others. No request,
// flag, default, range check or exit code changes.

const (
	// The exact sentence both flag helps and agentic-usage must carry
	// (whitespace-normalised, so a doc line wrap is not a failure).
	openTaskLimitBoundSentence3605 = "It bounds the matcher only: an assigner may still assign a task directly to a worker that holds others."
	// The matcher-side phrase that replaces the old "a worker ... may hold" claim.
	openTaskLimitMatcherPhrase3605 = "open tasks the platform's matcher lets one worker of"
	// The old claim, which reads as a refusal of any assign past the limit.
	openTaskLimitOldClaim3605 = "may hold at once"
)

func squash3605(s string) string { return strings.Join(strings.Fields(s), " ") }

func openTaskLimitHelpLine3605(t *testing.T, verb string) string {
	t.Helper()
	f, out := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"agent", verb, "--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	help := squash3605(out.String())
	i := strings.Index(help, "--open-task-limit")
	if i < 0 {
		t.Fatalf("agent %s --help has no --open-task-limit:\n%s", verb, out.String())
	}
	rest := help[i:]
	// the flag's own entry ends where the next flag starts
	if j := strings.Index(rest[2:], " --"); j >= 0 {
		rest = rest[:j+2]
	}
	return rest
}

// Kills: wording left as "a worker may hold N" on either command; matcher-only or
// direct-assignment half missing from either command.
func TestAgentOpenTaskLimitHelpNamesMatcherOnlyAndDirectAssign3605(t *testing.T) {
	for _, verb := range []string{"create", "update"} {
		t.Run(verb, func(t *testing.T) {
			got := openTaskLimitHelpLine3605(t, verb)
			for _, want := range []string{openTaskLimitMatcherPhrase3605, openTaskLimitBoundSentence3605,
				"a whole number from 1 to 100", "server default 1 on create", "omitted keeps the current limit on update"} {
				if !strings.Contains(got, want) {
					t.Errorf("agent %s --open-task-limit help lacks %q:\n%s", verb, want, got)
				}
			}
			if strings.Contains(got, openTaskLimitOldClaim3605) {
				t.Errorf("agent %s help still says a worker %q:\n%s", verb, openTaskLimitOldClaim3605, got)
			}
		})
	}
}

// Kills: agentic-usage entry left on the old wording or only half corrected.
func TestAgenticUsageOpenTaskLimitNamesMatcherOnlyAndDirectAssign3605(t *testing.T) {
	doc := squash3605(agentic.Doc())
	i := strings.Index(doc, "`agent create|update --open-task-limit <N>`")
	if i < 0 {
		t.Fatal("agentic-usage lost the --open-task-limit entry")
	}
	entry := doc[i:]
	if j := strings.Index(entry, " # "); j >= 0 { // entry ends at the next section marker
		entry = entry[:j]
	}
	if len(entry) > 2500 {
		entry = entry[:2500]
	}
	for _, want := range []string{openTaskLimitMatcherPhrase3605, openTaskLimitBoundSentence3605,
		"not a cap on assignment", "cor:agt:060:05",
		"whole number from 1 to 100", "the CLI adds no range check"} {
		if !strings.Contains(entry, want) {
			t.Errorf("agentic-usage --open-task-limit entry lacks %q:\n%.900s", want, entry)
		}
	}
	if strings.Contains(entry, openTaskLimitOldClaim3605) {
		t.Errorf("agentic-usage still says a worker %q", openTaskLimitOldClaim3605)
	}
}
