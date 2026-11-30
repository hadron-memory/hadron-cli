package orca

import (
	"context"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#1390: `hadron orca terminal context reset`, the one command in the
// group that types into a terminal.

func (r *rig) reset(t *testing.T, json bool, args ...string) (int, string) {
	t.Helper()
	r.f.JSON = json
	r.out.Reset()
	r.errs.Reset()
	cmd := newCmdContextReset(r.f, r.env)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true // the root's job in the CLI
	cmd.SetArgs(args)
	cmd.SetOut(r.out)
	cmd.SetErr(r.out)
	err := cmd.ExecuteContext(context.Background())
	if err != nil && !json {
		r.out.WriteString(err.Error())
	}
	return exitcode.FromError(err), r.out.String()
}

// sends is every send the fake Orca saw.
func (r *rig) sends() []string {
	var out []string
	for _, c := range r.orca.commands {
		if strings.HasPrefix(c, "terminal send") {
			out = append(out, c)
		}
	}
	return out
}

func TestResetSendsTheAgentsClearCommand1390(t *testing.T) {
	r := newRig(t)
	r.joshua(idleScreen)
	code, out := r.reset(t, true, "Joshua", "--yes")
	m := decode(t, out)
	keys(t, m, "contract", "worker", "terminal", "result", "command", "reason", "checkedAt")
	if code != 0 || m["contract"] != "terminal-context-reset@1" || m["result"] != "sent" || m["command"] != "/clear" ||
		m["reason"] != nil || m["worker"] != "Joshua" || m["terminal"] != "term_j" {
		t.Fatalf("exit %d: %v", code, m)
	}
	s := r.sends()
	if len(s) != 1 || !strings.HasPrefix(s[0], "terminal send --terminal term_j --text /clear --enter") {
		t.Fatalf("sends %q", s)
	}

	r = newRig(t)
	r.ada(codexScreen)
	code, out = r.reset(t, false, "Ada", "--yes")
	if code != 0 || strings.TrimSpace(out) != "Ada sent /new" {
		t.Fatalf("codex: exit %d %q", code, out)
	}
	if s := r.sends(); len(s) != 1 || !strings.Contains(s[0], "--text /new --enter") {
		t.Fatalf("codex sends %q", s)
	}
}

// Every state but idle at an empty prompt is refused: exit 5, the receipt
// names the reason, and nothing is sent.
func TestResetRefusesAndTypesNothing1390(t *testing.T) {
	for name, c := range map[string]struct {
		setup  func(*rig)
		reason string
	}{
		"busy":                 {func(r *rig) { r.joshua(busyScreen) }, "busy"},
		"draft":                {func(r *rig) { r.joshua(draftScreen) }, "draft"},
		"menu":                 {func(r *rig) { r.joshua(menuScreen) }, "menu_or_question"},
		"usage limit":          {func(r *rig) { r.joshua(limitScreen) }, "rate_limited"},
		"unrecognized":         {func(r *rig) { r.joshua(oddScreen) }, "unrecognized"},
		"liveness unknown":     {func(r *rig) { r.joshua(strayScreen) }, "unrecognized"},
		"disagreeing families": {func(r *rig) { r.joshua(codexScreen) }, "unrecognized"},
		"bare shell":           {func(r *rig) { r.joshua([]string{"orca@host:~/w$"}); r.orca.terms[0]["agentIdentity"] = nil }, "bare_shell"},
		"no screen":            {func(r *rig) { r.joshua(idleScreen); r.orca.sources = map[string]string{"term_j": "screen-unavailable"} }, "no_screen"},
		"not connected":        {func(r *rig) { r.joshua(idleScreen); r.orca.terms[0]["connected"] = false }, "no_agent"},
		"several agent terminals": {func(r *rig) {
			r.joshua(idleScreen)
			r.orca.terms = append(r.orca.terms, term("term_j2", "/w/joshua", "claude"))
			r.orca.screens["term_j2"] = idleScreen
		}, "multiple_terminals"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			c.setup(r)
			code, out := r.reset(t, true, "Joshua", "--yes")
			m := decode(t, out)
			if code != exitcode.Conflict || m["result"] != "refused" || m["reason"] != c.reason || m["command"] != nil {
				t.Fatalf("exit %d: %v", code, m)
			}
			if s := r.sends(); len(s) != 0 {
				t.Fatalf("a refusal typed: %q", s)
			}
		})
	}
}

// The second check, just before the send, sees a fresh list and screen: a
// screen that changed, a process that changed, a terminal that went away, or
// a process id Orca does not show all refuse with nothing typed.
func TestResetRechecksBeforeItTypes1390(t *testing.T) {
	changed := func(r *rig, edit func(m map[string]any)) {
		later := term("term_j", "/w/joshua", "claude")
		edit(later)
		r.orca.laterTerms = []map[string]any{later}
	}
	for name, c := range map[string]struct {
		setup  func(*rig)
		reason string
	}{
		"turn started":       {func(r *rig) { r.orca.laterScreens = map[string][]string{"term_j": busyScreen} }, "busy"},
		"someone typed":      {func(r *rig) { r.orca.laterScreens = map[string][]string{"term_j": draftScreen} }, "draft"},
		"a dialog opened":    {func(r *rig) { r.orca.laterScreens = map[string][]string{"term_j": menuScreen} }, "menu_or_question"},
		"another agent":      {func(r *rig) { r.orca.laterScreens = map[string][]string{"term_j": codexScreen} }, "unrecognized"},
		"another process":    {func(r *rig) { changed(r, func(m map[string]any) { m["incarnationId"] = "inc-other" }) }, "terminal_changed"},
		"another worktree":   {func(r *rig) { changed(r, func(m map[string]any) { m["worktreePath"] = "/w/elsewhere" }) }, "terminal_changed"},
		"terminal went away": {func(r *rig) { r.orca.laterTerms = []map[string]any{} }, "terminal_changed"},
		// Orca and the screen agree on another agent behind the same process
		// id: the clear command chosen at the first check would be wrong.
		"agent switched": {func(r *rig) {
			changed(r, func(m map[string]any) { m["agentIdentity"] = "codex" })
			r.orca.laterScreens = map[string][]string{"term_j": codexScreen}
		}, "terminal_changed"},
		"no process id shown": {func(r *rig) { delete(r.orca.terms[0], "incarnationId") }, "terminal_changed"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.joshua(idleScreen)
			c.setup(r)
			code, out := r.reset(t, true, "Joshua", "--yes")
			m := decode(t, out)
			if code != exitcode.Conflict || m["result"] != "refused" || m["reason"] != c.reason {
				t.Fatalf("exit %d: %v", code, m)
			}
			if s := r.sends(); len(s) != 0 {
				t.Fatalf("typed after a failed recheck: %q", s)
			}
			if r.orca.lists < 2 && c.reason != "terminal_changed" {
				t.Fatalf("no fresh list before the send (%d)", r.orca.lists)
			}
		})
	}
}

// Off a terminal and without --yes nothing is typed: exit 2, before the
// second check.
func TestResetNeedsYesOffATerminal1390(t *testing.T) {
	r := newRig(t)
	r.joshua(idleScreen)
	code, out := r.reset(t, false, "Joshua")
	if code != exitcode.Usage || !strings.Contains(out, "--yes") {
		t.Fatalf("exit %d %q", code, out)
	}
	if s := r.sends(); len(s) != 0 {
		t.Fatalf("typed without --yes: %q", s)
	}
}

// Orca refusing the send is send_failed, exit 1, and the send is not retried
// as a second typing.
func TestResetSendFailed1390(t *testing.T) {
	r := newRig(t)
	r.joshua(idleScreen)
	r.orca.sendRefused = true
	code, out := r.reset(t, true, "Joshua", "--yes")
	if m := decode(t, out); code != exitcode.Error || m["result"] != "send_failed" || m["command"] != "/clear" || m["reason"] != nil {
		t.Fatalf("exit %d: %v", code, m)
	}
	if s := r.sends(); len(s) != 1 {
		t.Fatalf("sends %q", s)
	}
}

// The probes' resolution rules hold for the reset: off-host exit 10 with no
// server read, and the unknown-name cases are one answer.
func TestResetResolvesLikeTheProbes1390(t *testing.T) {
	r := newRig(t)
	r.orca.down = true
	if code, _ := r.reset(t, true, "Joshua", "--yes"); code != exitcode.OrcaUnreachable || len(r.reads.calls) != 0 {
		t.Fatalf("off host: exit %d, reads %v", code, r.reads.calls)
	}
	r = newRig(t)
	r.joshua(idleScreen)
	_, nobody := r.reset(t, false, "Nobody", "--yes")
	_, ada := r.reset(t, false, "Ada", "--yes") // a worker with no terminal here
	if !strings.Contains(nobody, "no such worker or terminal on this host") || nobody != ada {
		t.Fatalf("answers differ: %q vs %q", nobody, ada)
	}
	if s := r.sends(); len(s) != 0 {
		t.Fatalf("typed: %q", s)
	}
}

// `context reset` is a subcommand of the `context` probe, and the probe still
// answers a worker name.
func TestContextResetIsASubcommand1390(t *testing.T) {
	r := newRig(t)
	r.joshua(idleScreen)
	cmd := newCmdContext(r.f, r.env)
	cmd.SetArgs([]string{"reset", "Joshua"})
	cmd.SetOut(r.out)
	cmd.SetErr(r.out)
	// Without --yes off a terminal: the reset's own refusal, proof it ran.
	if code := exitcode.FromError(cmd.ExecuteContext(context.Background())); code != exitcode.Usage {
		t.Fatalf("context reset: exit %d", code)
	}
	if code, out := r.probe(t, "context", true, "Joshua"); code != 0 || decode(t, out)["contract"] != "terminal-context@1" {
		t.Fatalf("context probe: exit %d %s", code, out)
	}
}
