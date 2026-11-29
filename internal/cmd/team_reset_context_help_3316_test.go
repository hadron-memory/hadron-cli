package cmd

import (
	"strings"
	"testing"
)

// hadron-cli#3316 item 3: the reset-context help and agentic-usage say what the helper check does: every directory
// above the helper, up to the root, even above a directory only the user can enter. The old sentence said only that
// "the helper's directories" must not be writable, which overclaimed (the walk used to stop at a sealed directory).
func TestResetContextHelpAndAgenticUsageSayTheWalkGoesToTheRoot3316(t *testing.T) {
	h := flatHelp3208(t, "team", "session", "reset-context", "--help")
	for _, want := range []string{"Every directory above the helper, up to the root", "even above a directory only you can enter", "A symlink on the way is followed, must be yours or root's", "checked again just before the helper runs"} {
		if !strings.Contains(h, want) {
			t.Errorf("the reset-context help must say %q:\n%s", want, h)
		}
	}
	if strings.Contains(h, "The helper's directories must not be writable") {
		t.Error("the old sentence overclaims what was checked")
	}
	u := flatHelp3208(t, "agentic-usage")
	if !strings.Contains(u, "every directory above it up to the root is owned by you or root") {
		t.Error("agentic-usage must say the helper's ancestors are walked up to the root (cli#3316)")
	}
}
