package delivery

import (
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/orcaterm"
)

// cli#3750: a worker whose last turn ended on an API 529 shows an empty
// composer with the harness's resend placeholder, which Orca reports as a
// draft. The wake is delivered, not held `draft`.
var claude529 = []string{
	"✻ Brewed for 1m 55s · done 7:15 AM",
	"● API Error: 529 Overloaded. This is a server-side issue, usually temporary — try again in a moment.",
	rule, "❯", rule, "  ⏵⏵ bypass permissions on (shift+tab to cycle)",
}

const resendHint = "Resend your message to try again"

func TestDeliversPastTheResendHintAfterAn529_3750(t *testing.T) {
	for _, draft := range []string{resendHint} {
		t.Run(draft, func(t *testing.T) {
			h := newHarness(t)
			h.orca.screens["term_j"] = []*orcaterm.Screen{{Source: "screen", Tail: claude529, Draft: draft}}
			o := h.deliver(h.batch())
			if o.Kind != Delivered || len(h.orca.sends) != 1 {
				t.Fatalf("outcome %+v sends %d holds %+v", o, len(h.orca.sends), h.server.holds)
			}
		})
	}
}

// Control: a person's text under the same error stays held and is never typed
// over; and the hold is re-read on the next attempt, so it lifts once the
// composer is empty.
func TestAnActualDraftAfterAn529StaysHeld_3750(t *testing.T) {
	h := newHarness(t)
	typed := append([]string(nil), claude529...)
	typed[3] = "❯ please retry the build"
	h.orca.screens["term_j"] = []*orcaterm.Screen{{Source: "screen", Tail: typed, Draft: "please retry the build"}}
	h.wantHold(h.deliver(h.batch()), HoldDraft)
	h.wantNoSend()
	h.orca.screens["term_j"] = []*orcaterm.Screen{{Source: "screen", Tail: claude529, Draft: resendHint}}
	if o := h.deliver(h.batch()); o.Kind != Delivered {
		t.Fatalf("after the draft cleared: %+v", o)
	}
}

// A person who types exactly the hint shows it on the prompt line: held.
func TestTypedExactHintAfterAn529StaysHeld_3750(t *testing.T) {
	for _, typed := range []string{resendHint, "R"} {
		h := newHarness(t)
		tail := append([]string(nil), claude529...)
		tail[3] = "❯ " + typed
		h.orca.screens["term_j"] = []*orcaterm.Screen{{Source: "screen", Tail: tail, Draft: typed}}
		h.wantHold(h.deliver(h.batch()), HoldDraft)
		h.wantNoSend()
	}
}

// Orca blanks a person's text in the tail and reports it only as the draft: the
// single letter, or any other text, under a 529 and a bare box is held and
// never typed beside (cli#3751 LOCAL F1).
func TestABlankedBoxWithADraftAfterAn529StaysHeld_3750(t *testing.T) {
	for _, draft := range []string{"R", "please retry the build"} {
		h := newHarness(t)
		h.orca.screens["term_j"] = []*orcaterm.Screen{{Source: "screen", Tail: claude529, Draft: draft}}
		h.wantHold(h.deliver(h.batch()), HoldDraft)
		h.wantNoSend()
	}
}
