package orca

// The read probes of `hadron orca terminal` (cli#1390): input, last-turn,
// context and model-family. Each reads ONE terminal's screen and prints a
// versioned contract (internal/terminalprobe). They share one resolver and
// one Orca client that can only list and read: a probe cannot type into a
// terminal, whatever its code does.

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/orcaterm"
	"github.com/hadron-memory/hadron-cli/internal/output"
	tp "github.com/hadron-memory/hadron-cli/internal/terminalprobe"
	ts "github.com/hadron-memory/hadron-cli/internal/terminalstatus"
	"github.com/spf13/cobra"
)

// errNoTarget is every way a name fails to reach one terminal on this host:
// no such worker, a worker the App cannot see, and a worker with no terminal
// here. One message for all of them, so the answer says nothing about which.
func errNoTarget() error {
	return exitcode.Newf(exitcode.NotFound, "no such worker or terminal on this host (the name given is not shown)")
}

// pickWorker is the one worker arg names, in order of certainty: a worker id,
// then a name spelled exactly, then a name differing only in case. The first
// tier with a match decides; two matches in it are ambiguous (exit 2, the
// name not repeated), never a silent pick. No match is errNoTarget.
func pickWorker(ws []Worker, arg string) (*Worker, error) {
	tiers := []func(Worker) bool{
		func(w Worker) bool { return w.ID == arg },
		func(w Worker) bool { return w.Name == arg },
		func(w Worker) bool { return strings.EqualFold(w.Name, arg) },
	}
	for _, match := range tiers {
		var found []*Worker
		for i := range ws {
			if match(ws[i]) {
				found = append(found, &ws[i])
			}
		}
		switch len(found) {
		case 0:
			continue
		case 1:
			return found[0], nil
		}
		return nil, exitcode.Newf(exitcode.Usage, "the name given matches more than one of the App's workers: pass the worker id or the terminal id (the name given is not shown)")
	}
	return nil, errNoTarget()
}

// probed is one terminal, read once, as every probe needs it.
type probed struct {
	worker   *string
	t        orcaterm.Terminal
	terminal string
	sc       *orcaterm.Screen
	obs      orcaterm.Observation
	// family is the agent family the screen and Orca agree on; "" when
	// neither shows one or they disagree.
	family string
	// shown is the family the screen itself draws ("" when it draws none).
	shown    string
	multiple bool
	now      time.Time
	scope    string // which App answered a name, for text mode
}

// resolveProbe finds the one terminal arg names (a terminal id, or a worker
// name or id of the App) and reads it through client. Orca is listed first, so
// off the host every probe exits 10 before anything else is asked.
func resolveProbe(ctx context.Context, f *cmdutil.Factory, env Env, client *orcaterm.Client, arg string) (probed, error) {
	terms, err := client.List(ctx)
	if err != nil {
		return probed{}, exitcode.Newf(exitcode.OrcaUnreachable, "Orca is not reachable on this host: `hadron orca` reads Orca terminals and needs the Orca CLI and app here")
	}
	bound := map[string]Bound{}
	for _, t := range terms {
		if b, ok := env.BoundAt(ctx, t.WorktreePath); ok {
			bound[t.Handle] = b
		}
	}
	p := probed{now: env.Now()}
	var own []orcaterm.Terminal
	arg = strings.TrimSpace(arg)
	if t := terminalByHandle(terms, arg); t != nil {
		own = []orcaterm.Terminal{*t}
		if b, ok := bound[t.Handle]; ok && b.WorkerName != "" {
			name := b.WorkerName
			p.worker = &name
		}
	} else {
		app, source, err := resolveApp(f, bound, "")
		if err != nil {
			return probed{}, err
		}
		reads, err := env.Reads(ctx, app)
		if err != nil {
			return probed{}, api.MapError(err)
		}
		ws, err := reads.Workers(ctx)
		if err != nil {
			// MapError keeps an already-coded error as it is, so this also
			// covers a Reads that returns a raw transport error.
			return probed{}, api.MapError(err)
		}
		p.scope = "App " + app + " (" + source + ")"
		found, err := pickWorker(ws, arg)
		if err != nil {
			return probed{}, err
		}
		for _, t := range terms {
			if b, ok := bound[t.Handle]; ok && b.WorkerID == found.ID {
				own = append(own, t)
			}
		}
		if len(own) == 0 {
			return probed{}, errNoTarget()
		}
		name := found.Name
		p.worker = &name
	}
	pick, multiple := readOwn(ctx, client, p.now, own)
	if multiple {
		p.multiple = true
		return p, nil
	}
	p.read(pick.t, pick.sc, pick.obs)
	return p, nil
}

// read records one terminal's screen and the family it shows.
func (p *probed) read(t orcaterm.Terminal, sc *orcaterm.Screen, obs orcaterm.Observation) {
	p.t, p.terminal, p.sc, p.obs = t, t.Handle, sc, obs
	shown, id := orcaterm.ScreenAgentFamily(sc), t.Identity()
	p.shown, p.family = shown, ""
	switch {
	case shown != "" && id != "" && shown != id:
		// Two disagreeing signals: no family, so every probe answers unknown.
	case shown != "":
		p.family = shown
	default:
		p.family = id
	}
}

// unreadable is why the screen cannot answer at all, or nil when the family is
// known and the screen draws it. strict also refuses a screen the agent has
// covered (a usage limit, or a menu or question), which hides the composer
// and the turn.
func (p probed) unreadable(strict bool) *tp.Reason {
	r := func(x tp.Reason) *tp.Reason { return &x }
	if p.multiple {
		return r(tp.MultipleTerminals)
	}
	switch p.obs.Reason {
	case ts.NoAgent:
		return r(tp.NoAgent)
	case ts.NoScreen:
		return r(tp.NoScreen)
	case ts.BareShell:
		return r(tp.BareShell)
	}
	if p.family == "" || p.sc == nil {
		return r(tp.Unrecognized)
	}
	if strict {
		switch p.obs.Reason {
		case ts.RateLimited:
			return r(tp.RateLimited)
		case ts.MenuOrQuestion:
			return r(tp.MenuOrQuestion)
		}
	}
	// Orca's identity alone is not a screen the probe recognizes: a fact is
	// read only from a screen that draws the agent, or from a menu or
	// question, which is a recognized screen of its own.
	if p.shown == "" && p.obs.Reason != ts.MenuOrQuestion {
		return r(tp.Unrecognized)
	}
	return nil
}

// probeSpec is one probe command: its help, how it builds its contract from a
// read terminal, and its text line.
type probeSpec struct {
	use, short, long, example string
	build                     func(p probed) any
	text                      func(dto any) string
	subs                      []*cobra.Command
}

func newProbeCmd(f *cmdutil.Factory, env Env, s probeSpec) *cobra.Command {
	cmd := &cobra.Command{
		Use:     s.use,
		Short:   s.short,
		Long:    s.long,
		Example: s.example,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Read probes get a client that can only list and read.
			p, err := resolveProbe(cmd.Context(), f, env, orcaterm.NewReadOnlyClient(env.Orca), args[0])
			if err != nil {
				return err
			}
			if p.scope != "" && !f.JSON {
				if _, err := fmt.Fprintln(f.IOStreams.ErrOut, "scope:", output.SafeCell(p.scope)); err != nil {
					return err
				}
			}
			dto := s.build(p)
			return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
				_, err := fmt.Fprintln(w, s.text(dto))
				return err
			})
		},
	}
	cmd.AddCommand(s.subs...)
	return cmd
}

// label is how a text line names the terminal: the worker, else the handle.
func label(worker, terminal *string) string {
	if worker != nil {
		return output.SafeCell(*worker)
	}
	if terminal == nil {
		return "(no single terminal)"
	}
	return output.SafeCell(*terminal)
}

func reasonNote(r *tp.Reason) string {
	if r == nil {
		return ""
	}
	return " (" + string(*r) + ")"
}

// probeArgs is how every command here finds its terminal, and its exits.
const probeArgs = `
Orca is the terminal app this team runs its workers in. <worker|terminal-id>
is an Orca terminal id, or the name or id of one of the App's active workers,
whose terminal is the one in a worktree whose worker-session binding (written
by hadron team session start) names the worker. A terminal id needs no
server. A name is looked up among the App's workers, so it needs your usual
sign-in; the App is --app, else the App context, else the one App the
bindings on this host name (several: pass --app). A name that is no worker, a
worker the App does not show, and a worker with no terminal on this host all
exit 4 with the same message, which does not repeat the name. A worker id
matches first, then an exact name, then a name in another case; two workers
matching at the same step exit 2 (pass the id).
`

// probeCommon is the help every read probe shares: how a name is found, what
// it never does, the keys and the exits.
const probeCommon = probeArgs + `
It reads one screen and never types into a terminal: its Orca client can only
list and read. Orca must be running on this host with its CLI on PATH;
otherwise exit 10, before anything else is asked.

Every key is always present, null when it does not apply. worker is null for
a terminal bound to no worker; terminal is null when several agent terminals
are bound to the worker. reason is null unless the probe answered unknown, and
then one of: no_agent, no_screen, bare_shell, multiple_terminals,
unrecognized, rate_limited, menu_or_question, not_shown (the screen is
recognized but does not draw this fact now). Exit 0 whenever a contract was
printed, unknown included.`

func newCmdInput(f *cmdutil.Factory, env Env) *cobra.Command {
	return newProbeCmd(f, env, probeSpec{
		use:   "input <worker|terminal-id>",
		short: "Show what sits in a worker's prompt box (terminal-input@1)",
		long: `Reads what sits in the prompt box of one worker's agent terminal and prints the
versioned terminal-input@1 contract:

  input  empty    nothing typed
         draft    text typed and not sent; text holds it when the screen shows it
         menu     a menu or question is on screen instead of the prompt box
         unknown  the screen does not show the prompt box (see reason)

With --json the keys are: contract, worker, terminal, input, text, reason,
checkedAt.

  {"contract":"terminal-input@1","worker":"Joshua","terminal":"term_50a6","input":"draft","text":"fix the flaky test","reason":null,"checkedAt":"2026-10-29T16:31:40Z"}

A draft's text is what someone typed, so it may be private: it is printed as
the screen shows it, and text mode makes it safe for a terminal.
` + probeCommon,
		example: `  hadron orca terminal input Joshua
  hadron orca terminal input term_50a6 --json`,
		build: func(p probed) any { return buildInput(p) },
		text: func(dto any) string {
			r := dto.(tp.InputResult)
			line := label(r.Worker, r.Terminal) + " " + string(r.Input) + reasonNote(r.Reason)
			if r.Text != nil {
				line += ": " + output.SafeCell(*r.Text)
			}
			return line
		},
	})
}

func buildInput(p probed) tp.InputResult {
	res := tp.InputResult{Contract: tp.InputContract, Worker: p.worker, Terminal: p.term(), Input: tp.InputUnknown, CheckedAt: p.checkedAt()}
	if r := p.unreadable(false); r != nil {
		res.Reason = r
		return res
	}
	if p.obs.Reason == ts.RateLimited {
		res.Reason = reason(tp.RateLimited)
		return res
	}
	state, _ := orcaterm.ReadComposerAt(p.sc, p.family, p.now)
	switch state {
	case orcaterm.ComposerEmpty:
		res.Input = tp.InputEmpty
	case orcaterm.ComposerOwn, orcaterm.ComposerDraft:
		res.Input = tp.InputDraft
		if text, ok := orcaterm.ComposerText(p.sc, p.family); ok {
			res.Text = &text
		}
	case orcaterm.ComposerQuestion:
		res.Input = tp.InputMenu
	default:
		res.Reason = reason(tp.Unrecognized)
	}
	return res
}

func newCmdLastTurn(f *cmdutil.Factory, env Env) *cobra.Command {
	return newProbeCmd(f, env, probeSpec{
		use:   "last-turn <worker|terminal-id>",
		short: "Show whether a worker's turn runs and when its last one ended (terminal-last-turn@1)",
		long: `Reads the latest turn of one worker's agent terminal and prints the versioned
terminal-last-turn@1 contract:

  turn  running   a turn is running now
        finished  no turn runs, and the screen shows when the last one ended
        unknown   the screen shows neither (see reason)

For a finished turn, endedAt is the time the agent drew under it, in UTC.
The agent draws a time of day only, so its date is inferred, never read: it
is the latest date, in this host's zone, at which that time is not after the
terminal's last output as Orca reports it, else not after now. The time of
day is exact; the date can be wrong by whole days. It is right when nothing
printed after the turn ended. It is late by one day per full day that output
went on after the turn (a background shell), and, when Orca reports no last
output, by one day per full day the terminal has been idle.

durationSeconds is how long the turn ran, read from the same line; it is null
when that line draws no duration. Both are null unless the turn is finished.
With --json the keys are: contract, worker, terminal, turn, endedAt,
durationSeconds, reason, checkedAt.

  {"contract":"terminal-last-turn@1","worker":"Joshua","terminal":"term_50a6","turn":"finished","endedAt":"2026-10-29T15:54:00Z","durationSeconds":70,"reason":null,"checkedAt":"2026-10-29T16:31:40Z"}
` + probeCommon,
		example: `  hadron orca terminal last-turn Joshua
  hadron orca terminal last-turn term_50a6 --json`,
		build: func(p probed) any { return buildLastTurn(p) },
		text: func(dto any) string {
			r := dto.(tp.LastTurnResult)
			line := label(r.Worker, r.Terminal) + " " + string(r.Turn) + reasonNote(r.Reason)
			if r.EndedAt != nil {
				line += ", ended " + r.EndedAt.UTC().Format(time.RFC3339)
			}
			if r.DurationSeconds != nil {
				line += ", ran " + strconv.Itoa(*r.DurationSeconds) + "s"
			}
			return line
		},
	})
}

func buildLastTurn(p probed) tp.LastTurnResult {
	res := tp.LastTurnResult{Contract: tp.LastTurnContract, Worker: p.worker, Terminal: p.term(), Turn: tp.TurnUnknown, CheckedAt: p.checkedAt()}
	if r := p.unreadable(true); r != nil {
		res.Reason = r
		return res
	}
	live, _ := orcaterm.IdleProofAt(p.sc, p.family, p.now)
	switch live {
	case orcaterm.Busy:
		res.Turn = tp.TurnRunning
		return res
	case orcaterm.Idle:
	default:
		res.Reason = reason(tp.Unrecognized)
		return res
	}
	anchor := p.lastOutput()
	at := orcaterm.LastTurnAt(p.sc, p.family, anchor)
	if at == nil {
		res.Reason = reason(tp.NotShown)
		return res
	}
	utc := at.UTC()
	res.Turn, res.EndedAt = tp.TurnFinished, &utc
	if d, ok := orcaterm.LastTurnDuration(p.sc, p.family, anchor); ok {
		res.DurationSeconds = &d
	}
	return res
}

func newCmdContext(f *cmdutil.Factory, env Env) *cobra.Command {
	return newProbeCmd(f, env, probeSpec{
		use:   "context <worker|terminal-id>",
		short: "Show how much context a worker's agent says is left (terminal-context@1)",
		long: `Reads the context figure the agent draws in its footer and prints the versioned
terminal-context@1 contract. The agents draw different figures, so measure says
which one percentLeft is:

  context_window      Codex: "62% context left", a share of the whole window
  until_auto_compact  Claude Code: "Context left until auto-compact: 7%", what
                      is left before it compacts the conversation. Claude Code
                      draws it only when the figure is low, so most of the time
                      this answers unknown (not_shown).

A worker named reset can be reached by its terminal id or worker id.

percentLeft and measure are both set, or both null with a reason. Only the
footer under the prompt box counts, never a figure higher up in the
transcript. With --json the keys are: contract, worker, terminal, percentLeft,
measure, reason, checkedAt.

  {"contract":"terminal-context@1","worker":"Jibril","terminal":"term_80ae","percentLeft":62,"measure":"context_window","reason":null,"checkedAt":"2026-10-29T16:31:40Z"}
` + probeCommon,
		example: `  hadron orca terminal context Jibril
  hadron orca terminal context term_80ae --json`,
		build: func(p probed) any { return buildContext(p) },
		subs:  []*cobra.Command{newCmdContextReset(f, env)},
		text: func(dto any) string {
			r := dto.(tp.ContextResult)
			if r.PercentLeft == nil || r.Measure == nil {
				return label(r.Worker, r.Terminal) + " unknown" + reasonNote(r.Reason)
			}
			return fmt.Sprintf("%s %d%% left (%s)", label(r.Worker, r.Terminal), *r.PercentLeft, *r.Measure)
		},
	})
}

func buildContext(p probed) tp.ContextResult {
	res := tp.ContextResult{Contract: tp.ContextContract, Worker: p.worker, Terminal: p.term(), CheckedAt: p.checkedAt()}
	if r := p.unreadable(true); r != nil {
		res.Reason = r
		return res
	}
	n, measure, ok := orcaterm.ContextLeft(p.sc, p.family)
	if !ok {
		res.Reason = reason(tp.NotShown)
		return res
	}
	m := string(measure)
	res.PercentLeft, res.Measure = &n, &m
	return res
}

func newCmdModelFamily(f *cmdutil.Factory, env Env) *cobra.Command {
	return newProbeCmd(f, env, probeSpec{
		use:   "model-family <worker|terminal-id>",
		short: "Show which agent and model family a worker's terminal shows (terminal-model-family@1)",
		long: `Reads which agent and model one worker's terminal shows and prints the versioned
terminal-model-family@1 contract:

  agent   claude-code | codex       the agent the screen shows
  model   the model name it draws   Codex draws it in its footer; Claude Code
                                    only in its start banner, until that
                                    scrolls away
  family  claude | codex | glm | kimi

A Codex terminal is the codex family whatever its model, so family can be
set while model is null (its footer not drawn) and reason is null. A Claude Code
terminal also runs GLM and Kimi models, so its family is known only while
its banner shows the model; otherwise family is null with reason not_shown,
and a model name on no list is null with reason unrecognized. Nothing is
guessed from the worker's name or role. With --json the keys are: contract,
worker, terminal, agent, family, model, reason, checkedAt.

  {"contract":"terminal-model-family@1","worker":"Joshua","terminal":"term_50a6","agent":"claude-code","family":"claude","model":"Sonnet 5.5","reason":null,"checkedAt":"2026-10-29T16:31:40Z"}
` + probeCommon,
		example: `  hadron orca terminal model-family Joshua
  hadron orca terminal model-family term_50a6 --json`,
		build: func(p probed) any { return buildModelFamily(p) },
		text: func(dto any) string {
			r := dto.(tp.ModelFamilyResult)
			line := label(r.Worker, r.Terminal)
			if r.Agent != nil {
				line += " " + *r.Agent
			}
			if r.Family != nil {
				line += " " + *r.Family
			} else {
				line += " unknown" + reasonNote(r.Reason)
			}
			if r.Model != nil {
				line += ": " + output.SafeCell(*r.Model)
			}
			return line
		},
	})
}

func buildModelFamily(p probed) tp.ModelFamilyResult {
	res := tp.ModelFamilyResult{Contract: tp.ModelFamilyContract, Worker: p.worker, Terminal: p.term(), CheckedAt: p.checkedAt()}
	if r := p.unreadable(false); r != nil {
		res.Reason = r
		return res
	}
	str := func(s string) *string { return &s }
	model, shown := orcaterm.ShownModel(p.sc, p.family)
	if shown {
		res.Model = str(model)
	}
	switch p.family {
	case "codex":
		res.Agent, res.Family = str(tp.AgentCodex), str("codex")
	case "claude":
		res.Agent = str(tp.AgentClaudeCode)
		switch fam := orcaterm.ModelFamily(model); {
		case !shown:
			res.Reason = reason(tp.NotShown)
		case fam == "":
			res.Reason = reason(tp.Unrecognized)
		default:
			res.Family = str(fam)
		}
	default:
		res.Reason = reason(tp.Unrecognized)
	}
	return res
}

// lastOutput is the latest moment a turn stamp on this screen can name: the
// terminal's last output as Orca reports it (a turn ends before its stamp is
// drawn), else, with no such report or one in the future, the read time. A
// stamp draws a time of day only; this bounds the date it gets.
func (p probed) lastOutput() time.Time {
	ms, err := strconv.ParseInt(p.t.LastOutputAt, 10, 64)
	if err != nil || ms <= 0 {
		return p.now
	}
	at := time.UnixMilli(ms).In(p.now.Location())
	if at.After(p.now) {
		return p.now
	}
	return at
}

// term is the terminal key: null when no single terminal was read.
func (p probed) term() *string {
	if p.terminal == "" {
		return nil
	}
	t := p.terminal
	return &t
}

// checkedAt is when the screen was read, in UTC to the second, as
// terminal-status@1 prints it.
func (p probed) checkedAt() time.Time { return p.now.UTC().Truncate(time.Second) }

func reason(r tp.Reason) *tp.Reason { return &r }
