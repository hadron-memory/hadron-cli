package delivery

import (
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/orcaterm"
)

// cli#3528: a due wake for an idle Codex worker whose screen carries the
// standalone `[default]` row is delivered, not held screen-unknown. The tail
// is Julius's held screen (internal/orcaterm/testdata/codex-default-row-3528).
var codexIdleDefaultRow = []string{
	"• Done.",
	"  Worked for 2m 34s • 2:01 PM",
	"› Ask Codex to do anything",
	"  GPT-6.1 Terra medium · ~/orca/workspaces/hadron-cli/julius · Recover session and mine tasks · Main",
	"  [default]",
	"  ← for agents · ? for shortcuts                                                  ⚠ 1 warning · f2 to view",
}

func TestDeliversIntoAnIdleCodexWithTheDefaultRow3528(t *testing.T) {
	h := newHarness(t)
	h.r.TUI = "codex"
	h.orca.terms[0].AgentIdentity = ptr("codex")
	h.orca.screens["term_j"] = []*orcaterm.Screen{screen(codexIdleDefaultRow)}
	o := h.deliver(h.batch())
	if o.Kind != Delivered || len(h.orca.sends) != 1 || len(h.server.acks) != 1 {
		t.Fatalf("outcome %+v sends %d acks %d holds %+v", o, len(h.orca.sends), len(h.server.acks), h.server.holds)
	}
	if s := h.orca.sends[0]; s.text != h.batch().Text || s.opts.Interrupt || s.opts.EnterOnly {
		t.Fatalf("sent %+v", s)
	}
}

// Control: typed text over the same rows is held as a draft and never typed
// into.
func TestHoldsACodexDraftOverTheDefaultRow3528(t *testing.T) {
	h := newHarness(t)
	h.r.TUI = "codex"
	h.orca.terms[0].AgentIdentity = ptr("codex")
	tail := append([]string(nil), codexIdleDefaultRow...)
	tail[2] = "› please also " + canary
	h.orca.screens["term_j"] = []*orcaterm.Screen{screen(tail)}
	h.wantHold(h.deliver(h.batch()), HoldDraft)
	h.wantNoSend()
}
