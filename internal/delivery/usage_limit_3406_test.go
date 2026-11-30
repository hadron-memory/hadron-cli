package delivery

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/orcaterm"
)

// cli#3406: delivery types into a terminal whose usage limit has lifted, the
// reading `orca terminal status` already gives (cli#3090), and nowhere else.
// Pinned on the captured screens; the capture's reset is 2026-11-30 03:22:43Z.

var usageLimit3406 = []string{"wrap-after-date", "wrap-before-date", "wrap-before-reset"}

var reset3406 = time.Date(2026, 11, 30, 3, 22, 43, 0, time.UTC)

func capture3406(t *testing.T, name string) *orcaterm.Screen {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "orcaterm", "testdata", "usage-limit-3090", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	sc := orcaterm.NewClient(func(context.Context, []string) orcaterm.Result { return orcaterm.Result{Stdout: string(b)} }).ReadScreen(context.Background(), "h")
	if sc == nil {
		t.Fatalf("%s: unreadable capture", name)
	}
	return sc
}

func TestDeliveryTypesPastALiftedUsageLimit3406(t *testing.T) {
	for _, name := range usageLimit3406 {
		for _, at := range []time.Time{reset3406, reset3406.Add(time.Hour)} {
			t.Run(name+"/"+at.Format("15:04:05"), func(t *testing.T) {
				h := newHarness(t)
				h.now = at
				h.orca.screens["term_j"] = []*orcaterm.Screen{capture3406(t, name)}
				if o := h.deliver(h.batch()); o.Kind != Delivered || len(h.orca.sends) != 1 {
					t.Fatalf("outcome %+v sends %+v, want delivered with one send", o, h.orca.sends)
				}
			})
		}
	}
}

func TestDeliveryHoldsUnderAStandingUsageLimit3406(t *testing.T) {
	for _, name := range usageLimit3406 {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.now = reset3406.Add(-time.Second)
			h.orca.screens["term_j"] = []*orcaterm.Screen{capture3406(t, name)}
			if o := h.deliver(h.batch()); o.Kind != Held {
				t.Fatalf("outcome %+v, want held", o)
			}
			h.wantNoSend()
		})
	}
}

// Past the reset, anything but the bare placeholder still holds.
func TestDeliveryStillHoldsOtherDraftsPastTheReset3406(t *testing.T) {
	box := func(tail []string) int { return len(tail) - 3 }
	for name, change := range map[string]func(*orcaterm.Screen){
		"another draft":              func(sc *orcaterm.Screen) { sc.Draft = "Retry" },
		"a longer draft starting R":  func(sc *orcaterm.Screen) { sc.Draft = "R " },
		"text drawn in the composer": func(sc *orcaterm.Screen) { sc.Tail[box(sc.Tail)] = "❯ R" },
		"newer output under the error": func(sc *orcaterm.Screen) {
			sc.Tail = slices.Insert(sc.Tail, box(sc.Tail)-1, "● Reading the file now")
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.now = reset3406.Add(time.Hour)
			sc := capture3406(t, "wrap-after-date")
			change(sc)
			h.orca.screens["term_j"] = []*orcaterm.Screen{sc}
			if o := h.deliver(h.batch()); o.Kind == Delivered {
				t.Fatalf("delivered over %q: %+v", name, o)
			}
			h.wantNoSend()
		})
	}
}
