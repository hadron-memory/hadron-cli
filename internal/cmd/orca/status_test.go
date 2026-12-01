package orca

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/config"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/orcaterm"
	"github.com/hadron-memory/hadron-cli/internal/output"
	ts "github.com/hadron-memory/hadron-cli/internal/terminalstatus"
)

var clock = time.Date(2026, 10, 29, 16, 31, 40, 0, time.UTC)

const rule = "────────────────────────────────────────────────────────────"

var (
	claudeHint = "  ⏵⏵ bypass permissions on (shift+tab to cycle)"
	idleScreen = []string{"⏺ Done.", "✻ Worked for 1m 10s · done 3:54 PM", rule, "❯ ", rule, claudeHint}
	busyScreen = []string{"✽ Bunning… (5m 55s · ↓ 15.6k tokens)", rule, "❯ ", rule, claudeHint}
	menuScreen = []string{"Do you want to proceed?", "❯ 1. Yes", "  2. No, and tell Claude what to do differently (esc)"}
)

// fakeOrca answers `orca terminal list` and `terminal read` from fixtures.
type fakeOrca struct {
	down     bool
	terms    []map[string]any
	screens  map[string][]string
	sources  map[string]string // a read's `source`, "screen" unless named here (cli#2677)
	commands []string
	// cli#1390 (context reset): what a SECOND list or read answers, to change
	// the terminal between the check and the send; and whether Orca accepts a
	// send.
	laterTerms   []map[string]any
	laterScreens map[string][]string
	sendRefused  bool
	// laterListDown and laterReadDown fail the second list or read;
	// sendUnconfirmed answers every send ok:false with a retry id, as an
	// ambiguous transport failure does.
	laterListDown   bool
	laterReadDown   bool
	sendUnconfirmed bool
	lists           int
	reads           map[string]int
}

func (o *fakeOrca) run(_ context.Context, argv []string) orcaterm.Result {
	o.commands = append(o.commands, strings.Join(argv, " "))
	if o.down {
		return orcaterm.Result{Code: 1, Stderr: "call failed: executable file not found"}
	}
	switch argv[0] + " " + argv[1] {
	case "terminal list":
		o.lists++
		if o.lists > 1 && o.laterListDown {
			return orcaterm.Result{Code: 1, Stderr: "orca stopped"}
		}
		terms := o.terms
		if o.lists > 1 && o.laterTerms != nil {
			terms = o.laterTerms
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "result": map[string]any{"terminals": terms}})
		return orcaterm.Result{Stdout: string(b)}
	case "terminal send":
		if o.sendUnconfirmed {
			return orcaterm.Result{Code: 1, Stdout: `{"ok":false,"error":{"code":"timeout","data":{"requestId":"req-1"}}}`}
		}
		if o.sendRefused {
			return orcaterm.Result{Code: 1, Stdout: `{"ok":false,"error":{"code":"terminal_busy"}}`}
		}
		return orcaterm.Result{Stdout: `{"ok":true,"result":{"send":{"accepted":true,"prompt":{"stages":["submitted"]}}}}`}
	case "terminal read":
		if o.reads == nil {
			o.reads = map[string]int{}
		}
		o.reads[argv[3]]++
		if o.laterReadDown && o.reads[argv[3]] > 1 {
			return orcaterm.Result{Code: 1}
		}
		tail, ok := o.screens[argv[3]]
		if later, has := o.laterScreens[argv[3]]; has && o.reads[argv[3]] > 1 {
			tail, ok = later, true
		}
		if !ok {
			return orcaterm.Result{Code: 1}
		}
		source := "screen"
		if v, named := o.sources[argv[3]]; named {
			source = v
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "result": map[string]any{"terminal": map[string]any{"source": source, "tail": tail}}})
		return orcaterm.Result{Stdout: string(b)}
	}
	return orcaterm.Result{Code: 1}
}

func term(handle, worktree, family string) map[string]any {
	m := map[string]any{"handle": handle, "worktreePath": worktree, "connected": true, "writable": true, "incarnationId": "inc-" + handle}
	if family != "" {
		m["agentIdentity"] = family
	}
	return m
}

type fakeReads struct {
	workers []Worker
	subs    map[string][]ts.Ticker
	due     map[string][]ts.DueTick
	dueErr  error
	subsErr error
	// workersErr is returned as is, unmapped, as a Reads other than
	// graphReads might.
	workersErr error
	calls      map[string]int
}

func (r *fakeReads) count(k string) {
	if r.calls == nil {
		r.calls = map[string]int{}
	}
	r.calls[k]++
}
func (r *fakeReads) Workers(context.Context) ([]Worker, error) {
	r.count("workers")
	return r.workers, r.workersErr
}
func (r *fakeReads) Subscriptions(context.Context) (map[string][]ts.Ticker, error) {
	r.count("subs")
	return r.subs, r.subsErr
}
func (r *fakeReads) DueTicks(context.Context, []string) (map[string][]ts.DueTick, error) {
	r.count("due")
	return r.due, r.dueErr
}

type rig struct {
	orca  *fakeOrca
	reads *fakeReads
	out   *strings.Builder
	errs  *strings.Builder
	env   Env
	f     *cmdutil.Factory
}

func newRig(t *testing.T) *rig {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HADRON_APP", "")
	io, _, _ := output.Test()
	out, errs := &strings.Builder{}, &strings.Builder{}
	io.Out = output.Tracked(out)
	io.ErrOut = errs
	r := &rig{
		orca: &fakeOrca{screens: map[string][]string{}},
		reads: &fakeReads{
			workers: []Worker{{ID: "w_j", Name: "Joshua"}, {ID: "w_a", Name: "Ada"}},
			subs:    map[string][]ts.Ticker{"w_j": {{ID: "tk5", Name: "base", Interval: 5 * time.Minute}}, "w_a": {{ID: "tk5", Name: "base", Interval: 5 * time.Minute}}},
			due:     map[string][]ts.DueTick{},
		},
		out:  out,
		errs: errs,
		f: &cmdutil.Factory{IOStreams: io, AppFlag: "hrn:app:x:team",
			ConfigFn: config.Load},
	}
	r.env = Env{
		Orca: r.orca.run,
		Now:  func() time.Time { return clock },
		Reads: func(context.Context, string) (Reads, error) {
			return r.reads, nil
		},
		BoundAt: func(_ context.Context, wt string) (Bound, bool) {
			switch wt {
			case "/w/joshua":
				return Bound{WorkerID: "w_j", WorkerName: "Joshua", AppID: "app1"}, true
			case "/w/ada":
				return Bound{WorkerID: "w_a", WorkerName: "Ada", AppID: "app1"}, true
			}
			return Bound{}, false
		},
	}
	return r
}

func (r *rig) run(t *testing.T, json bool, args ...string) (int, string) {
	t.Helper()
	r.f.JSON = json
	r.out.Reset()
	r.errs.Reset()
	cmd := newCmdStatus(r.f, r.env)
	cmd.SetArgs(args)
	cmd.SetOut(r.out)
	cmd.SetErr(r.out)
	err := cmd.ExecuteContext(context.Background())
	return exitcode.FromError(err), r.out.String()
}

func (r *rig) joshua(screen []string) {
	r.orca.terms = append(r.orca.terms, term("term_j", "/w/joshua", "claude"))
	r.orca.screens["term_j"] = screen
}

func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("not one JSON object: %v\n%s", err, s)
	}
	return m
}

func TestStatusIdleJSONAndText(t *testing.T) {
	r := newRig(t)
	r.joshua(idleScreen)
	code, out := r.run(t, true, "Joshua")
	m := decode(t, out)
	if code != 0 || m["contract"] != "terminal-status@1" || m["status"] != "idle" || m["prompt"] != "empty" || m["worker"] != "Joshua" || m["terminal"] != "term_j" || m["reason"] != nil {
		t.Fatalf("exit %d: %v", code, m)
	}
	if m["lastTurnAt"] != "2026-10-29T15:54:00Z" || m["checkedAt"] != "2026-10-29T16:31:40Z" {
		t.Fatalf("times: %v", m)
	}
	if code, out := r.run(t, false, "Joshua"); code != 0 || strings.TrimSpace(out) != "Joshua idle" {
		t.Fatalf("text mode %d %q", code, out)
	}
}

func TestStatusDarkRule(t *testing.T) {
	due := func(ago time.Duration) map[string][]ts.DueTick {
		return map[string][]ts.DueTick{"w_j": {{TickerID: "tk5", TickerName: "base", DueAt: clock.Add(-ago)}}}
	}
	for name, c := range map[string]struct {
		screen []string
		due    map[string][]ts.DueTick
		status string
		reason any
	}{
		"idle screen, tick due and unanswered": {idleScreen, due(6 * time.Minute), "dark", "no_turn_for_due_ticker"},
		"same screen, nothing due":             {idleScreen, nil, "idle", nil},
		"due but within the interval":          {idleScreen, due(2 * time.Minute), "idle", nil},
		"busy outranks dark":                   {busyScreen, due(time.Hour), "busy", nil},
		"locked outranks dark":                 {menuScreen, due(time.Hour), "locked", "menu_or_question"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.joshua(c.screen)
			r.reads.due = c.due
			code, out := r.run(t, true, "Joshua")
			m := decode(t, out)
			if code != 0 || m["status"] != c.status || m["reason"] != c.reason {
				t.Fatalf("exit %d: %v", code, m)
			}
			// A dark worker at an empty prompt is the one to push.
			if c.status == "dark" && m["prompt"] != "empty" {
				t.Fatalf("dark prompt %v", m["prompt"])
			}
		})
	}
}

func TestStatusDetailIsLocalOnly(t *testing.T) {
	r := newRig(t)
	r.joshua(idleScreen)
	r.reads.due = map[string][]ts.DueTick{"w_j": {{TickerID: "tk5", TickerName: "base", DueAt: clock.Add(-6 * time.Minute)}}}
	_, out := r.run(t, true, "Joshua")
	if strings.Contains(out, "detail") || strings.Contains(out, "tk5") {
		t.Fatalf("detail reached the JSON: %s", out)
	}
	if _, text := r.run(t, false, "Joshua"); !strings.Contains(text, "tk5") || !strings.HasPrefix(text, "Joshua dark (no_turn_for_due_ticker)") {
		t.Fatalf("text mode lost the detail: %q", text)
	}
}

func TestStatusNoTerminalIsDarkNotAnError(t *testing.T) {
	r := newRig(t)
	r.orca.terms = []map[string]any{term("term_o", "/w/other", "claude")}
	code, out := r.run(t, true, "Joshua")
	m := decode(t, out)
	if code != 0 || m["status"] != "dark" || m["reason"] != "no_terminal" || m["terminal"] != nil {
		t.Fatalf("exit %d: %v", code, m)
	}
}

func TestStatusOffTheOrcaHostExits10(t *testing.T) {
	r := newRig(t)
	r.orca.down = true
	code, out := r.run(t, true, "Joshua")
	if code != 10 || exitcode.OrcaUnreachable != 10 {
		t.Fatalf("exit %d, want 10", code)
	}
	if strings.Contains(out, "terminal-status@1") {
		t.Fatalf("a status was printed off-host: %s", out)
	}
}

func TestStatusRefusedWakeReadFailsClosedForIdleOnly(t *testing.T) {
	r := newRig(t)
	r.reads.dueErr = exitcode.Newf(exitcode.Forbidden, "not permitted to read another worker's wakes")
	r.joshua(idleScreen)
	r.orca.terms = append(r.orca.terms, term("term_a", "/w/ada", "claude"))
	r.orca.screens["term_a"] = busyScreen
	_, out := r.run(t, true, "--all")
	var rows []map[string]any
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("want one array of 2: %v\n%s", err, out)
	}
	by := map[string]map[string]any{}
	for _, m := range rows {
		by[m["worker"].(string)] = m
	}
	if by["Joshua"]["status"] != "locked" || by["Joshua"]["reason"] != "unrecognized" {
		t.Fatalf("idle with a refused wake read must fail closed: %v", by["Joshua"])
	}
	if by["Ada"]["status"] != "busy" {
		t.Fatalf("busy keeps its status: %v", by["Ada"])
	}
	if strings.Contains(out, "not permitted") {
		t.Fatalf("refusal text reached the JSON: %s", out)
	}
}

func TestStatusAllIsOneArrayOneEntryPerWorker(t *testing.T) {
	r := newRig(t)
	r.joshua(idleScreen)
	_, out := r.run(t, true, "--all")
	var rows []map[string]any
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("not an array: %v\n%s", err, out)
	}
	if len(rows) != 2 || rows[0]["worker"] != "Joshua" || rows[1]["worker"] != "Ada" || rows[1]["reason"] != "no_terminal" {
		t.Fatalf("rows: %v", rows)
	}
	// One call for the whole team, not one per worker.
	if r.reads.calls["due"] != 1 || r.reads.calls["subs"] != 1 {
		t.Fatalf("reads: %v", r.reads.calls)
	}
}

func TestStatusByTerminalIDNeedsNoServerWhenUnbound(t *testing.T) {
	r := newRig(t)
	r.f.AppFlag = ""
	r.orca.terms = []map[string]any{term("term_x", "/w/unbound", "claude")}
	r.orca.screens["term_x"] = idleScreen
	code, out := r.run(t, true, "term_x")
	m := decode(t, out)
	if code != 0 || m["status"] != "idle" || m["worker"] != nil || m["terminal"] != "term_x" {
		t.Fatalf("exit %d: %v", code, m)
	}
	if len(r.reads.calls) != 0 {
		t.Fatalf("server read for an unbound terminal: %v", r.reads.calls)
	}
}

func TestStatusUsage(t *testing.T) {
	r := newRig(t)
	r.joshua(idleScreen)
	for name, args := range map[string][]string{"neither": {}, "both": {"Joshua", "--all"}} {
		if code, _ := r.run(t, true, args...); code != exitcode.Usage {
			t.Errorf("%s: exit %d, want %d", name, code, exitcode.Usage)
		}
	}
	if code, _ := r.run(t, true, "Nobody"); code != exitcode.NotFound {
		t.Errorf("unknown worker: exit %d, want %d", code, exitcode.NotFound)
	}
}

func TestStatusAgentOutranksShellInTheSameWorktree(t *testing.T) {
	r := newRig(t)
	r.orca.terms = []map[string]any{term("term_sh", "/w/joshua", ""), term("term_j", "/w/joshua", "claude")}
	r.orca.screens["term_sh"] = []string{"user@host:~$"}
	r.orca.screens["term_j"] = idleScreen
	_, out := r.run(t, true, "Joshua")
	if m := decode(t, out); m["status"] != "idle" || m["terminal"] != "term_j" {
		t.Fatalf("%v", m)
	}
}

func TestStatusTwoAgentsFailClosed(t *testing.T) {
	r := newRig(t)
	r.orca.terms = []map[string]any{term("term_1", "/w/joshua", "claude"), term("term_2", "/w/joshua", "claude")}
	r.orca.screens["term_1"], r.orca.screens["term_2"] = idleScreen, idleScreen
	_, out := r.run(t, true, "Joshua")
	if m := decode(t, out); m["status"] != "locked" || m["reason"] != "multiple_terminals" || m["terminal"] != nil || m["prompt"] != "unknown" || m["contract"] != "terminal-status@1" {
		t.Fatalf("two agent terminals must read multiple_terminals with terminal null (the documented shape): %v", m)
	}
	// Today's message text is kept.
	if _, text := r.run(t, false, "Joshua"); !strings.Contains(text, "locked (multiple_terminals)") || !strings.Contains(text, "more than one agent terminal is bound to this worker") {
		t.Fatalf("text: %q", text)
	}
}

// cli#2677: Orca having no rendered screen is not a screen nobody could match.
func TestStatusScreenUnavailableIsNoScreen2677(t *testing.T) {
	r := newRig(t)
	r.orca.terms = []map[string]any{term("term_1", "/w/joshua", "claude")}
	r.orca.screens["term_1"] = []string{"Ran 5 shell commands"}
	r.orca.sources = map[string]string{"term_1": "screen-unavailable"}
	code, out := r.run(t, true, "Joshua")
	m := decode(t, out)
	if code != 0 || m["status"] != "locked" || m["reason"] != "no_screen" || m["prompt"] != "unknown" || m["contract"] != "terminal-status@1" {
		t.Fatalf("code=%d %v", code, m)
	}
	if _, text := r.run(t, false, "Joshua"); !strings.HasPrefix(text, "Joshua locked (no_screen)") || strings.Contains(text, "unrecognized") {
		t.Fatalf("text: %q", text)
	}
}

// The command only reads: it never sends, and a guard on the runner would
// refuse a send anyway.
func TestStatusOnlyListsAndReads(t *testing.T) {
	r := newRig(t)
	r.joshua(idleScreen)
	r.run(t, true, "Joshua")
	for _, c := range r.orca.commands {
		if !strings.HasPrefix(c, "terminal list") && !strings.HasPrefix(c, "terminal read") {
			t.Fatalf("unexpected orca call %q", c)
		}
	}
}

// The App is resolved through a fallback chain (--app, the App context, a
// worker-session binding). Text mode says which branch answered, on stderr so
// the one-line stdout contract and the JSON stay untouched.
func TestStatusTextNamesTheAmbientApp(t *testing.T) {
	r := newRig(t)
	r.joshua(idleScreen)
	r.run(t, false, "Joshua")
	if got := r.errs.String(); !strings.Contains(got, "hrn:app:x:team") || !strings.Contains(got, "--app") {
		t.Fatalf("scope line missing: %q", got)
	}
	r.f.AppFlag = ""
	r.run(t, false, "Joshua")
	if got := r.errs.String(); !strings.Contains(got, "app1") || !strings.Contains(got, "worker-session binding") {
		t.Fatalf("binding fallback not named: %q", got)
	}
	r.run(t, true, "Joshua")
	if r.errs.String() != "" {
		t.Fatalf("JSON mode wrote to stderr: %q", r.errs.String())
	}
}

// BLIND P2-2: with no --app, terminals bound to different Apps make the
// fallback ambiguous: refuse rather than pick one at random.
func TestStatusAmbiguousBindingAppsRequireAppFlag(t *testing.T) {
	r := newRig(t)
	r.f.AppFlag = ""
	r.joshua(idleScreen)
	r.orca.terms = append(r.orca.terms, term("term_o", "/w/other-team", "claude"))
	r.orca.screens["term_o"] = idleScreen
	inner := r.env.BoundAt
	r.env.BoundAt = func(ctx context.Context, wt string) (Bound, bool) {
		if wt == "/w/other-team" {
			return Bound{WorkerID: "w_o", WorkerName: "Other", AppID: "app2"}, true
		}
		return inner(ctx, wt)
	}
	if code, _ := r.run(t, true, "Joshua"); code != exitcode.Usage {
		t.Fatalf("exit %d, want usage", code)
	}
}

// A terminal chosen by id is judged against ITS binding's App, not an
// ambient one.
func TestStatusTerminalIDUsesItsOwnBindingApp(t *testing.T) {
	r := newRig(t)
	var asked string
	r.env.Reads = func(_ context.Context, app string) (Reads, error) { asked = app; return r.reads, nil }
	r.joshua(idleScreen)
	r.run(t, true, "term_j")
	if asked != "app1" {
		t.Fatalf("read evidence from App %q, want the terminal's own app1", asked)
	}
}

// LOCAL P2-4: server-controlled text (a refusal's message, ticker names, worker
// names) must not reach the human sink as terminal control bytes. JSON is
// unaffected (detail is never in it).
func TestStatusTextSanitizesForeignText(t *testing.T) {
	r := newRig(t)
	r.joshua(idleScreen)
	r.reads.workers[0].Name = "Josh\x1b[2Jua"
	r.env.BoundAt = func(context.Context, string) (Bound, bool) {
		return Bound{WorkerID: "w_j", WorkerName: "Josh\x1b[2Jua", AppID: "app1"}, true
	}
	r.reads.dueErr = errors.New("refused \x1b]52;c;ZXZpbA==\x07 \x1b[2J")
	_, out := r.run(t, false, "w_j")
	for _, bad := range []string{"\x1b", "\x07"} {
		if strings.Contains(out, bad) || strings.Contains(r.errs.String(), bad) {
			t.Fatalf("control byte %q reached the text sink: %q", bad, out)
		}
	}
	if !strings.Contains(out, "locked") {
		t.Fatalf("status lost: %q", out)
	}
}

// cli#1856 + cor:agt:050:11: a locked/unrecognized read names the line it could
// not match in the LOCAL text only. The screen line must never reach the JSON
// (a terminal event never carries screen text), while text mode shows it.
func TestStatusUnrecognizedNamesTheLineLocallyNeverInJSON1856(t *testing.T) {
	const odd = "totally unknown footer 4242"
	r := newRig(t)
	r.joshua([]string{"⏺ Done.", rule, "❯ ", rule, claudeHint, "  " + odd})
	code, out := r.run(t, true, "Joshua")
	m := decode(t, out)
	if code != 0 || m["status"] != "locked" || m["reason"] != "unrecognized" {
		t.Fatalf("exit %d: %v", code, m)
	}
	if strings.Contains(out, odd) || strings.Contains(out, "4242") || strings.Contains(out, "detail") {
		t.Fatalf("screen text reached the JSON: %s", out)
	}
	if _, text := r.run(t, false, "Joshua"); !strings.Contains(text, odd) || !strings.HasPrefix(text, "Joshua locked (unrecognized): could not match: ") {
		t.Fatalf("text mode must name the unmatched line: %q", text)
	}
}

// cli#2676: a usage-limit screen is locked/rate_limited with the reset in UTC.
func TestStatusUsageLimit2676(t *testing.T) {
	limit := []string{"⏺ Working", "  429 Usage limit reached for 5 hour ... reset 2026-11-20 16:45:32 (UTC+8)", rule, "❯ ", rule, claudeHint}
	r := newRig(t)
	r.joshua(limit)
	code, out := r.run(t, true, "Joshua")
	m := decode(t, out)
	if code != 0 || m["contract"] != "terminal-status@1" || m["status"] != "locked" || m["reason"] != "rate_limited" || m["resetAt"] != "2026-11-20T08:45:32Z" {
		t.Fatalf("exit %d: %v", code, m)
	}
	if strings.Contains(out, "Usage limit") || strings.Contains(out, "detail") {
		t.Fatalf("screen text reached the JSON: %s", out)
	}
	if code, text := r.run(t, false, "Joshua"); code != 0 || strings.TrimSpace(text) != "Joshua locked (rate_limited, until 08:45Z)" {
		t.Fatalf("text mode %d %q", code, text)
	}
}

func TestStatusUsageLimitWithoutAParsableTime2676(t *testing.T) {
	r := newRig(t)
	r.joshua([]string{"429 Usage limit reached for 5 hour ... try again later"})
	code, out := r.run(t, true, "Joshua")
	m := decode(t, out)
	if code != 0 || m["status"] != "locked" || m["reason"] != "rate_limited" {
		t.Fatalf("exit %d: %v", code, m)
	}
	if v, ok := m["resetAt"]; !ok || v != nil {
		t.Fatalf("resetAt must be present and null: %v", m)
	}
	if _, text := r.run(t, false, "Joshua"); strings.TrimSpace(text) != "Joshua locked (rate_limited)" {
		t.Fatalf("text mode %q", text)
	}
}

// A limit line with no offset is the host's local time, and the text says so.
func TestStatusUsageLimitNoOffsetSaysHostLocal2676(t *testing.T) {
	r := newRig(t)
	r.joshua([]string{"429 Usage limit reached for 5 hour ... reset 2026-10-29 18:45:32"})
	_, text := r.run(t, false, "Joshua")
	if !strings.HasPrefix(text, "Joshua locked (rate_limited, until ") || !strings.Contains(text, "host's local time") {
		t.Fatalf("text mode must say the time is the host's local time: %q", text)
	}
}
