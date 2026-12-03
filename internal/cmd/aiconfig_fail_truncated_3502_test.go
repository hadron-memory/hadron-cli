package cmd

import (
	"strings"
	"testing"
)

// cli#3502: `ai-config test --help` lists the chat status FAIL_TRUNCATED (hadron-server#5739, cap 256) and tells the reader
// the first fix, which is the config's max tokens. Red on main: the statuses block ends at UNSUPPORTED_PROVIDER. The stub-server
// pass-through of the value is pinned in TestAiConfig1951ChatProbeIsSentAndRenderedForEveryStatus (a regression pin, green on main).
func TestAiConfigTestHelpListsFailTruncated3502(t *testing.T) {
	text := renderHelp2558(t, []string{"ai-config", "test", "--help"})

	// Collapse whitespace so formatting changes do not break either assertion.
	flat := strings.Join(strings.Fields(text), " ")
	const listing = "FAIL_TRUNCATED the response hit the probe's output cap"
	if !strings.Contains(flat, listing) {
		t.Fatalf("--help lacks the FAIL_TRUNCATED status listing %q:\n%s", listing, text)
	}
	const sentence = "For FAIL_TRUNCATED, first check the config's max tokens: the probe uses at most 256, and less when the config sets less."
	if !strings.Contains(flat, sentence) {
		t.Fatalf("--help lacks the FAIL_TRUNCATED advice sentence %q:\n%s", sentence, text)
	}
}
