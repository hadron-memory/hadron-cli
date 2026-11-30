package orca

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/spf13/cobra"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

// cli#1390: the read probes of `hadron orca terminal` against the fake Orca.

var probeCmds = map[string]func(*rig) *cobra.Command{
	"input":        func(r *rig) *cobra.Command { return newCmdInput(r.f, r.env) },
	"last-turn":    func(r *rig) *cobra.Command { return newCmdLastTurn(r.f, r.env) },
	"context":      func(r *rig) *cobra.Command { return newCmdContext(r.f, r.env) },
	"model-family": func(r *rig) *cobra.Command { return newCmdModelFamily(r.f, r.env) },
}

func (r *rig) probe(t *testing.T, name string, json bool, args ...string) (int, string) {
	t.Helper()
	r.f.JSON = json
	r.out.Reset()
	r.errs.Reset()
	cmd := probeCmds[name](r)
	cmd.SetArgs(args)
	cmd.SetOut(r.out)
	cmd.SetErr(r.out)
	err := cmd.ExecuteContext(context.Background())
	if err != nil {
		r.out.WriteString(err.Error())
	}
	return exitcode.FromError(err), r.out.String()
}

var (
	draftScreen  = []string{"⏺ Done.", "✻ Worked for 1m 10s · done 3:54 PM", rule, "❯ fix the flaky test", rule, claudeHint}
	bannerScreen = []string{" ▐▛███▛█   Claude Code v2.1.303", "▝▜██████▀  Sonnet 5.5 · Claude Max", " ▝▝   ▝▝   ~/w/joshua", rule, "❯ ", rule, claudeHint}
	glmBanner    = []string{" ▐▛███▛█   Claude Code v2.1.303", "▝▜██████▀  glm-5.3 · API Usage Billing", " ▝▝   ▝▝   ~/w/joshua", rule, "❯ ", rule, claudeHint}
	oddBanner    = []string{" ▐▛███▛█   Claude Code v2.1.303", "▝▜██████▀  Mystery 9 · API Usage Billing", " ▝▝   ▝▝   ~/w/joshua", rule, "❯ ", rule, claudeHint}
	lowCtxScreen = []string{"⏺ Done.", "✻ Worked for 3s · done 3:54 PM", rule, "❯ ", rule, "  ⏵⏵ bypass permissions on · Context left until auto-compact: 7%"}
	codexScreen  = []string{"• Done.", "  Worked for 1m 14s • 3:16 PM", "› Ask Codex to do anything", "  GPT-6.1 Terra medium · ~/w/ada · Investigate", "  62% context left · ? for shortcuts"}
	// A turn stamp, then output nothing proves idle or busy: the liveness is
	// unknown, so the stamp may belong to an earlier turn.
	strayScreen = []string{"✻ Worked for 1m 10s · done 3:54 PM", "some stray output", rule, "❯ ", rule, claudeHint}
	limitScreen = []string{"⏺ Working", "  429 Usage limit reached for 5 hour ... reset 2026-11-20 16:45:32 (UTC+8)", rule, "❯ ", rule, claudeHint}
	// A screen no rule recognizes: no agent chrome, no shell prompt.
	oddScreen = []string{"%%%% something else entirely %%%%"}
)

func (r *rig) ada(screen []string) {
	r.orca.terms = append(r.orca.terms, term("term_a", "/w/ada", "codex"))
	r.orca.screens["term_a"] = screen
}

// keys pins the exact key set of one contract object.
func keys(t *testing.T, m map[string]any, want ...string) {
	t.Helper()
	var got []string
	for k := range m {
		got = append(got, k)
	}
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("keys %v, want %v", got, want)
	}
}

func TestProbeInputContract1390(t *testing.T) {
	for name, c := range map[string]struct {
		screen []string
		input  string
		text   any
		reason any
	}{
		"empty":                  {idleScreen, "empty", nil, nil},
		"draft with its text":    {draftScreen, "draft", "fix the flaky test", nil},
		"menu":                   {menuScreen, "menu", nil, nil},
		"unrecognized screen":    {oddScreen, "unknown", nil, "unrecognized"},
		"busy, empty prompt box": {busyScreen, "empty", nil, nil},
		"a usage limit":          {limitScreen, "unknown", nil, "rate_limited"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.joshua(c.screen)
			code, out := r.probe(t, "input", true, "Joshua")
			m := decode(t, out)
			keys(t, m, "contract", "worker", "terminal", "input", "text", "reason", "checkedAt")
			if code != 0 || m["contract"] != "terminal-input@1" || m["worker"] != "Joshua" || m["terminal"] != "term_j" ||
				m["input"] != c.input || m["text"] != c.text || m["reason"] != c.reason || m["checkedAt"] != "2026-10-29T16:31:40Z" {
				t.Fatalf("exit %d: %v", code, m)
			}
		})
	}
	r := newRig(t)
	r.joshua(draftScreen)
	if code, out := r.probe(t, "input", false, "Joshua"); code != 0 || strings.TrimSpace(out) != "Joshua draft: fix the flaky test" {
		t.Fatalf("text mode %d %q", code, out)
	}
	// worker is the App's spelling of the name, not the argument's.
	if code, out := r.probe(t, "input", true, "joshua"); code != 0 || decode(t, out)["worker"] != "Joshua" {
		t.Fatalf("worker from the argument: %d %s", code, out)
	}
}

func TestProbeLastTurnContract1390(t *testing.T) {
	for name, c := range map[string]struct {
		screen   []string
		turn     string
		endedAt  any
		duration any
		reason   any
	}{
		"finished, claude":              {idleScreen, "finished", "2026-10-29T15:54:00Z", float64(70), nil},
		"running":                       {busyScreen, "running", nil, nil, nil},
		"no stamp shown":                {bannerScreen, "unknown", nil, nil, "not_shown"},
		"menu hides it":                 {menuScreen, "unknown", nil, nil, "menu_or_question"},
		"a usage limit hides it":        {limitScreen, "unknown", nil, nil, "rate_limited"},
		"liveness unknown, stamp shown": {strayScreen, "unknown", nil, nil, "unrecognized"},
		"unrecognized":                  {oddScreen, "unknown", nil, nil, "unrecognized"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.joshua(c.screen)
			code, out := r.probe(t, "last-turn", true, "Joshua")
			m := decode(t, out)
			keys(t, m, "contract", "worker", "terminal", "turn", "endedAt", "durationSeconds", "reason", "checkedAt")
			if code != 0 || m["contract"] != "terminal-last-turn@1" || m["turn"] != c.turn || m["endedAt"] != c.endedAt ||
				m["durationSeconds"] != c.duration || m["reason"] != c.reason {
				t.Fatalf("exit %d: %v", code, m)
			}
		})
	}
	r := newRig(t)
	r.ada(codexScreen)
	code, out := r.probe(t, "last-turn", true, "Ada")
	m := decode(t, out)
	if code != 0 || m["turn"] != "finished" || m["endedAt"] != "2026-10-29T15:16:00Z" || m["durationSeconds"] != float64(74) {
		t.Fatalf("codex: exit %d: %v", code, m)
	}
	if code, out := r.probe(t, "last-turn", false, "Ada"); code != 0 || strings.TrimSpace(out) != "Ada finished, ended 2026-10-29T15:16:00Z, ran 74s" {
		t.Fatalf("text mode %d %q", code, out)
	}
}

func TestProbeContextContract1390(t *testing.T) {
	for name, c := range map[string]struct {
		codex   bool
		screen  []string
		pct     any
		measure any
		reason  any
	}{
		"claude, low":       {false, lowCtxScreen, float64(7), "until_auto_compact", nil},
		"claude, not drawn": {false, idleScreen, nil, nil, "not_shown"},
		"codex":             {true, codexScreen, float64(62), "context_window", nil},
		"unrecognized":      {false, oddScreen, nil, nil, "unrecognized"},
		"a usage limit":     {false, limitScreen, nil, nil, "rate_limited"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			who := "Joshua"
			if c.codex {
				r.ada(c.screen)
				who = "Ada"
			} else {
				r.joshua(c.screen)
			}
			code, out := r.probe(t, "context", true, who)
			m := decode(t, out)
			keys(t, m, "contract", "worker", "terminal", "percentLeft", "measure", "reason", "checkedAt")
			if code != 0 || m["contract"] != "terminal-context@1" || m["percentLeft"] != c.pct || m["measure"] != c.measure || m["reason"] != c.reason {
				t.Fatalf("exit %d: %v", code, m)
			}
		})
	}
	r := newRig(t)
	r.ada(codexScreen)
	if code, out := r.probe(t, "context", false, "Ada"); code != 0 || strings.TrimSpace(out) != "Ada 62% left (context_window)" {
		t.Fatalf("text mode %d %q", code, out)
	}
}

func TestProbeModelFamilyContract1390(t *testing.T) {
	for name, c := range map[string]struct {
		codex  bool
		screen []string
		agent  any
		family any
		model  any
		reason any
	}{
		"claude banner":        {false, bannerScreen, "claude-code", "claude", "Sonnet 5.5", nil},
		"glm on claude code":   {false, glmBanner, "claude-code", "glm", "glm-5.3", nil},
		"banner scrolled away": {false, idleScreen, "claude-code", nil, nil, "not_shown"},
		"a model on no list":   {false, oddBanner, "claude-code", nil, "Mystery 9", "unrecognized"},
		"codex":                {true, codexScreen, "codex", "codex", "GPT-6.1 Terra", nil},
		"unrecognized":         {false, oddScreen, nil, nil, nil, "unrecognized"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			who := "Joshua"
			if c.codex {
				r.ada(c.screen)
				who = "Ada"
			} else {
				r.joshua(c.screen)
			}
			code, out := r.probe(t, "model-family", true, who)
			m := decode(t, out)
			keys(t, m, "contract", "worker", "terminal", "agent", "family", "model", "reason", "checkedAt")
			if code != 0 || m["contract"] != "terminal-model-family@1" || m["agent"] != c.agent || m["family"] != c.family || m["model"] != c.model || m["reason"] != c.reason {
				t.Fatalf("exit %d: %v", code, m)
			}
		})
	}
}

// A screen from another agent family than Orca names is two disagreeing
// signals: every probe answers unknown, never the screen's family.
func TestProbeDisagreeingFamiliesHold1390(t *testing.T) {
	for name := range probeCmds {
		r := newRig(t)
		r.joshua(codexScreen) // Orca says claude
		code, out := r.probe(t, name, true, "Joshua")
		if m := decode(t, out); code != 0 || m["reason"] != "unrecognized" {
			t.Fatalf("%s: exit %d: %v", name, code, m)
		}
	}
}

// Off an Orca host every probe exits 10, before any other read.
func TestProbeOffHostExits10_1390(t *testing.T) {
	for name := range probeCmds {
		r := newRig(t)
		r.orca.down = true
		if code, _ := r.probe(t, name, true, "Joshua"); code != exitcode.OrcaUnreachable {
			t.Fatalf("%s: exit %d, want 10", name, code)
		}
		if len(r.reads.calls) != 0 {
			t.Fatalf("%s: read the server off-host: %v", name, r.reads.calls)
		}
	}
}

// A nonexistent name, a worker the App does not show, and a worker with no
// terminal on this host are one answer: exit 4, the same message.
func TestProbeUnknownNameIsOneAnswer1390(t *testing.T) {
	for name := range probeCmds {
		var answers []string
		for _, c := range []struct {
			arg   string
			setup func(*rig)
		}{
			{"Nobody", func(r *rig) { r.joshua(idleScreen) }},
			// Bound on this host, but not a worker the App shows.
			{"Hidden", func(r *rig) {
				r.orca.terms = append(r.orca.terms, term("term_h", "/w/hidden", "claude"))
				r.orca.screens["term_h"] = idleScreen
				prev := r.env.BoundAt
				r.env.BoundAt = func(ctx context.Context, wt string) (Bound, bool) {
					if wt == "/w/hidden" {
						return Bound{WorkerID: "w_h", WorkerName: "Hidden", AppID: "app2"}, true
					}
					return prev(ctx, wt)
				}
			}},
			// A worker of the App with no terminal on this host.
			{"Ada", func(r *rig) { r.joshua(idleScreen) }},
		} {
			r := newRig(t)
			c.setup(r)
			code, out := r.probe(t, name, true, c.arg)
			if code != exitcode.NotFound {
				t.Fatalf("%s %s: exit %d: %s", name, c.arg, code, out)
			}
			if strings.Contains(out, c.arg) {
				t.Fatalf("%s: the answer names %q: %s", name, c.arg, out)
			}
			answers = append(answers, out)
		}
		if answers[0] != answers[1] || answers[1] != answers[2] {
			t.Fatalf("%s: answers differ: %q", name, answers)
		}
	}
}

// Read probes never type: the fake Orca records no send, and the client they
// use refuses a send outright.
func TestProbesNeverSend1390(t *testing.T) {
	for name := range probeCmds {
		for _, screen := range [][]string{idleScreen, draftScreen, menuScreen, busyScreen, oddScreen} {
			r := newRig(t)
			r.joshua(screen)
			r.probe(t, name, true, "Joshua")
			r.probe(t, name, true, "term_j")
			for _, c := range r.orca.commands {
				if !strings.HasPrefix(c, "terminal list") && !strings.HasPrefix(c, "terminal read") {
					t.Fatalf("%s made %q", name, c)
				}
			}
		}
	}
}

// A terminal chosen by id answers without the server, and a terminal bound to
// no worker reports worker null.
func TestProbeByTerminalID1390(t *testing.T) {
	r := newRig(t)
	r.orca.terms = append(r.orca.terms, term("term_x", "/w/unbound", "claude"))
	r.orca.screens["term_x"] = idleScreen
	code, out := r.probe(t, "input", true, "term_x")
	m := decode(t, out)
	if code != 0 || m["worker"] != nil || m["terminal"] != "term_x" || m["input"] != "empty" {
		t.Fatalf("exit %d: %v", code, m)
	}
	if len(r.reads.calls) != 0 {
		t.Fatalf("a terminal id read the server: %v", r.reads.calls)
	}
}

// Two agent terminals bound to one worker: no single terminal, so unknown
// with multiple_terminals and terminal null.
func TestProbeMultipleTerminals1390(t *testing.T) {
	for name := range probeCmds {
		r := newRig(t)
		r.joshua(idleScreen)
		r.orca.terms = append(r.orca.terms, term("term_j2", "/w/joshua", "claude"))
		r.orca.screens["term_j2"] = idleScreen
		code, out := r.probe(t, name, true, "Joshua")
		m := decode(t, out)
		if code != 0 || m["reason"] != "multiple_terminals" || m["terminal"] != nil || m["worker"] != "Joshua" {
			t.Fatalf("%s: exit %d: %v", name, code, m)
		}
	}
}

// Gino's P2 (blind, 4b46afaf): a name never resolves to the last match. A
// worker id wins, then an exact name, then a case-folded one; two at one step
// is ambiguous, exit 2, without the name.
func TestProbeWorkerMatchOrder1390(t *testing.T) {
	setup := func() *rig {
		r := newRig(t)
		r.reads.workers = []Worker{{ID: "w_j", Name: "Joshua"}, {ID: "w_a", Name: "Ada"}, {ID: "w_x", Name: "joshua"}, {ID: "w_n", Name: "w_a"}}
		r.joshua(idleScreen)
		r.orca.terms = append(r.orca.terms, term("term_a", "/w/ada", "claude"))
		r.orca.screens["term_a"] = idleScreen
		return r
	}
	r := setup()
	if code, out := r.probe(t, "input", true, "Joshua"); code != 0 || decode(t, out)["worker"] != "Joshua" {
		t.Fatalf("exact name: %d %s", code, out)
	}
	// "w_a" is Ada's id and another worker's name: the id wins.
	if code, out := r.probe(t, "input", true, "w_a"); code != 0 || decode(t, out)["worker"] != "Ada" {
		t.Fatalf("id first: %d %s", code, out)
	}
	code, out := r.probe(t, "input", false, "JOSHUA")
	if code != exitcode.Usage || !strings.Contains(out, "more than one") || strings.Contains(out, "JOSHUA") {
		t.Fatalf("ambiguous: %d %q", code, out)
	}
	if len(r.orca.commands) == 0 {
		t.Fatal("Orca was not listed first")
	}
}

// Gino's P2: endedAt's date is bounded by the terminal's last output, so a
// terminal silent for two days does not read as finished today.
func TestProbeLastTurnDateFromLastOutput1390(t *testing.T) {
	r := newRig(t)
	r.joshua(idleScreen) // "done 3:54 PM"
	r.orca.terms[0]["lastOutputAt"] = clock.Add(-48 * time.Hour).Add(-30 * time.Minute).UnixMilli()
	code, out := r.probe(t, "last-turn", true, "Joshua")
	if m := decode(t, out); code != 0 || m["endedAt"] != "2026-10-27T15:54:00Z" || m["durationSeconds"] != float64(70) {
		t.Fatalf("exit %d: %v", code, m)
	}
	// A last output in the future proves nothing: the read time bounds it.
	r.orca.terms[0]["lastOutputAt"] = clock.Add(25 * time.Hour).UnixMilli()
	if _, out := r.probe(t, "last-turn", true, "Joshua"); decode(t, out)["endedAt"] != "2026-10-29T15:54:00Z" {
		t.Fatalf("future last output: %s", out)
	}
}

// The terminal-level reasons reach every probe's receipt.
func TestProbeTerminalReasons1390(t *testing.T) {
	for name, c := range map[string]struct {
		setup  func(*rig)
		reason string
	}{
		"not connected": {func(r *rig) { r.joshua(idleScreen); r.orca.terms[0]["connected"] = false }, "no_agent"},
		"no screen":     {func(r *rig) { r.joshua(idleScreen); r.orca.sources = map[string]string{"term_j": "screen-unavailable"} }, "no_screen"},
		"bare shell":    {func(r *rig) { r.joshua([]string{"orca@host:~/w$"}); r.orca.terms[0]["agentIdentity"] = nil }, "bare_shell"},
	} {
		for probe := range probeCmds {
			r := newRig(t)
			c.setup(r)
			code, out := r.probe(t, probe, true, "Joshua")
			if m := decode(t, out); code != 0 || m["reason"] != c.reason {
				t.Fatalf("%s %s: exit %d: %v", name, probe, code, m)
			}
		}
	}
}

// Codex through the command: an empty composer and a draft.
func TestProbeInputCodex1390(t *testing.T) {
	r := newRig(t)
	r.ada(codexScreen)
	if code, out := r.probe(t, "input", true, "Ada"); code != 0 || decode(t, out)["input"] != "empty" {
		t.Fatalf("empty: %d %s", code, out)
	}
	r = newRig(t)
	r.ada([]string{"• Done.", "  Worked for 3s • 3:16 PM", "› run the tests", "  GPT-6.1 Terra medium · ~/w/ada", "  ? for shortcuts"})
	if code, out := r.probe(t, "input", true, "Ada"); code != 0 || decode(t, out)["input"] != "draft" || decode(t, out)["text"] != "run the tests" {
		t.Fatalf("draft: %d %s", code, out)
	}
}

// model-family reads through a menu and a usage limit (only the strict probes
// refuse them): the agent is known, the banner is not drawn.
func TestProbeModelFamilyReadsThrough1390(t *testing.T) {
	for name, screen := range map[string][]string{"menu": menuScreen, "usage limit": limitScreen} {
		r := newRig(t)
		r.joshua(screen)
		code, out := r.probe(t, "model-family", true, "Joshua")
		if m := decode(t, out); code != 0 || m["agent"] != "claude-code" || m["family"] != nil || m["reason"] != "not_shown" {
			t.Fatalf("%s: exit %d: %v", name, code, m)
		}
	}
}

// Gino's P2 (blind delta): an error from the worker lookup leaves through
// api.MapError, like the env.Reads one before it, so a raw server refusal
// keeps its exit code instead of collapsing to 1.
func TestProbeWorkersErrorIsMapped1390(t *testing.T) {
	r := newRig(t)
	r.joshua(idleScreen)
	r.reads.workersErr = gqlerror.List{{Message: "not signed in", Extensions: map[string]any{"code": "UNAUTHENTICATED"}}}
	if code, out := r.probe(t, "input", true, "Joshua"); code != exitcode.AuthRequired {
		t.Fatalf("exit %d, want %d: %s", code, exitcode.AuthRequired, out)
	}
}
