package cmd

import (
	"strings"
	"testing"
)

// cli#2785: `coding pr seat` and `coding pr verdict` help state the review order,
// what a negative verdict does, and the remedy when a seat cannot bind or record:
// only a native verdict counts, so the remedy is a fresh seat bound --supersedes at
// the same head, with the signed PR receipt as evidence (never the record).
func TestTeamPRSeatVerdictHelpStatesReviewOrder2785(t *testing.T) {
	for _, leaf := range []string{"seat", "verdict"} {
		t.Run(leaf, func(t *testing.T) {
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"coding", "pr", leaf, "--help"})
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			help := strings.Join(strings.Fields(out.String()), " ")
			for _, s := range []string{
				"schedule, freeze, seat, verdict, finish",
				"A seat binds to a task that has not ended (PENDING or STARTED); only pr verdict needs it STARTED",
				"a finished seat cannot take a verdict",
				"A negative verdict at a head blocks every slot there until the head moves, its own reviewer re-rates it, or (once the seat is finished) its reviewer or whoever the App authorizes withdraws it with pr withdraw",
				"TASK_ENDED, REVIEW_SEAT_UNASSIGNED or REVIEW_HEAD_MISMATCH",
				"only a verdict recorded with pr verdict counts",
				"create a fresh seat task and bind it with --supersedes at the same head",
				"A signed PR receipt at the exact head is evidence, not the record",
				// cli#3471: --receipt is pr verdict's flag, so the remedy names it.
				"evidence, not the record: pass it to pr verdict with --receipt.",
			} {
				if !strings.Contains(help, s) {
					t.Errorf("%s help missing %q:\n%s", leaf, s, help)
				}
			}
			for _, bad := range []string{"pass it with --receipt", "is the record", "names the refusal code", "binds only while", "team process", "team's practice"} {
				if strings.Contains(help, bad) {
					t.Errorf("%s help must not say %q:\n%s", leaf, bad, help)
				}
			}
		})
	}
}

// cli#3471: naming pr verdict in the shared help adds no flag to pr seat.
func TestTeamPRSeatRefusesReceiptFlag3471(t *testing.T) {
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"coding", "pr", "seat", "AT0.1.1", "--slot", "qa",
		"--head", "0123456789abcdef0123456789abcdef01234567",
		"--receipt", "https://github.com/acme/app/pull/9#issuecomment-1"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "unknown flag") {
		t.Fatalf("pr seat --receipt: want an unknown-flag refusal, got %v", err)
	}
}
