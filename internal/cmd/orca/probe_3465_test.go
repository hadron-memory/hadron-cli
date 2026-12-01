package orca

import (
	"context"
	"strings"
	"testing"
)

// cli#3465: follow-ups to the hadron orca terminal probes (#1390).

// Item 4: a banner whose model holds a family word only inside a longer word
// answers family null, as a name on no list does (the Mystery 9 case).
func TestProbeModelFamilyWholeWord3465(t *testing.T) {
	akimi := []string{" ▐▛███▛█   Claude Code v2.1.303", "▝▜██████▀  Akimi 2 · API Usage Billing", " ▝▝   ▝▝   ~/w/joshua", rule, "❯ ", rule, claudeHint}
	r := newRig(t)
	r.joshua(akimi)
	code, out := r.probe(t, "model-family", true, "Joshua")
	m := decode(t, out)
	if code != 0 || m["family"] != nil || m["model"] != "Akimi 2" || m["agent"] != "claude-code" || m["reason"] != "unrecognized" {
		t.Fatalf("exit %d: %v", code, m)
	}
}

// countBindings wraps the rig's binding reader and counts its calls (one git
// call each in production).
func countBindings(r *rig) *int {
	n := 0
	inner := r.env.BoundAt
	r.env.BoundAt = func(ctx context.Context, wt string) (Bound, bool) {
		n++
		return inner(ctx, wt)
	}
	return &n
}

// threeTerminals is Joshua's, Ada's and an unbound terminal.
func threeTerminals(r *rig) {
	r.joshua(idleScreen)
	r.ada(codexScreen)
	r.orca.terms = append(r.orca.terms, term("term_u", "/w/unbound", "claude"))
	r.orca.screens["term_u"] = idleScreen
}

// F9: a terminal id needs only that terminal's binding; a name still reads
// every terminal's, once each.
func TestTerminalIDReadsOneBinding3465(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(t *testing.T, r *rig, arg string) (int, string)
	}{
		{"status", func(t *testing.T, r *rig, arg string) (int, string) { return r.run(t, true, arg) }},
		{"context", func(t *testing.T, r *rig, arg string) (int, string) { return r.probe(t, "context", true, arg) }},
		{"input", func(t *testing.T, r *rig, arg string) (int, string) { return r.probe(t, "input", true, arg) }},
	} {
		for arg, want := range map[string]int{"term_j": 1, "Joshua": 3} {
			t.Run(c.name+" "+arg, func(t *testing.T) {
				r := newRig(t)
				threeTerminals(r)
				calls := countBindings(r)
				code, out := c.run(t, r, arg)
				if m := decode(t, out); code != 0 || m["worker"] != "Joshua" {
					t.Fatalf("exit %d: %v", code, m)
				}
				if *calls != want {
					t.Fatalf("%d binding reads, want %d", *calls, want)
				}
			})
		}
	}
}

// F9 keeps terminal status's fallback: a terminal chosen by id, with no App
// context and a binding that names no App, still borrows the one App the
// other terminals' bindings name, or refuses when they name several.
func TestStatusTerminalIDKeepsTheBindingFallback3465(t *testing.T) {
	setup := func(t *testing.T, otherApp string) (*rig, *string) {
		r := newRig(t)
		r.f.AppFlag = ""
		threeTerminals(r)
		inner := r.env.BoundAt
		r.env.BoundAt = func(ctx context.Context, wt string) (Bound, bool) {
			switch wt {
			case "/w/joshua":
				return Bound{WorkerID: "w_j", WorkerName: "Joshua"}, true // names no App
			case "/w/unbound":
				return Bound{WorkerID: "w_o", WorkerName: "Other", AppID: otherApp}, true
			}
			return inner(ctx, wt)
		}
		asked := new(string)
		r.env.Reads = func(_ context.Context, app string) (Reads, error) { *asked = app; return r.reads, nil }
		return r, asked
	}
	t.Run("one App among the others", func(t *testing.T) {
		r, asked := setup(t, "app1")
		calls := countBindings(r)
		code, out := r.run(t, true, "term_j")
		m := decode(t, out)
		if code != 0 || m["status"] != "idle" || *asked != "app1" {
			t.Fatalf("exit %d, App %q: %v", code, *asked, m)
		}
		// The fallback reads the others' bindings, and the target's is
		// not read twice.
		if *calls != 3 {
			t.Fatalf("%d binding reads, want 3", *calls)
		}
	})
	t.Run("several Apps among the others", func(t *testing.T) {
		r, asked := setup(t, "app2")
		code, out := r.run(t, false, "term_j")
		if code != 0 || !strings.Contains(out, "locked (unrecognized)") || !strings.Contains(out, "bound to more than one App") || *asked != "" {
			t.Fatalf("exit %d, App %q: %s", code, *asked, out)
		}
	})
}
