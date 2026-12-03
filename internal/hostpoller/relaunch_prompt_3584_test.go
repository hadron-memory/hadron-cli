package hostpoller

import (
	"strings"
	"testing"
)

// cli#3584 item 1 (cor:agt:050:27 part 3): the host relaunch follows the shed's recovery prompt. It never prints the
// checkpoint's URN or reads it by address (a take is once), never calls it instructions, and never says "continue its
// next action". The host cannot see the note, so one text covers a note and "none" alike: take-checkpoint answers which.
func TestRelaunchPromptWithCheckpointFollowsTheShedPrompt3584(t *testing.T) {
	base := "Hadron relaunched worker joshua in its own worktree: run hadron team session recover."
	got := RelaunchPromptWithCheckpoint(base)
	if !strings.HasPrefix(got, base) {
		t.Errorf("the launch prompt must lead:\n%s", got)
	}
	for _, want := range []string{"hadron team session boot-prompt", "hadron team session take-checkpoint", "once", "status", "none"} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q:\n%s", want, got)
		}
	}
	for _, gone := range []string{"continue its next action", "node get", "hrn:node:", "checkpoints:", "boot prompt: read your checkpoint"} {
		if strings.Contains(got, gone) {
			t.Errorf("prompt still carries %q:\n%s", gone, got)
		}
	}
	// The base prompt already says "run hadron team session recover"; the appended order must put the boot prompt
	// before that recover and the take after it (blind P2).
	suffix := strings.TrimPrefix(got, base)
	b, r, tk := strings.Index(suffix, "boot-prompt"), strings.Index(suffix, "recover as above"), strings.Index(suffix, "take-checkpoint")
	// The base says "act on what it reports": the appended text must hold action back until the take is done (local P2).
	act := strings.Index(suffix, "Only then act")
	if b < 0 || r < b || tk < r || act < tk || !strings.Contains(suffix, "act on nothing until the third is done") {
		t.Errorf("want boot-prompt, then recover, then take-checkpoint:\n%s", suffix)
	}
}
