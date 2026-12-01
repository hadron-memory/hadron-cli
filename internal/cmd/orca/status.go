package orca

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/hostpoller"
	"github.com/hadron-memory/hadron-cli/internal/orcaterm"
	"github.com/hadron-memory/hadron-cli/internal/output"
	ts "github.com/hadron-memory/hadron-cli/internal/terminalstatus"
	"github.com/spf13/cobra"
)

// bindingFileName is the worker-session binding `hadron team session start`
// writes into a worktree's git directory.
const bindingFileName = "hadron-team-session.json"

// Bound is the worker a worktree's session binding names.
type Bound struct {
	WorkerID   string
	WorkerName string
	AppID      string
}

// Env is everything the command touches outside itself: tests inject fakes.
type Env struct {
	Orca    orcaterm.Runner
	Now     func() time.Time
	Reads   func(ctx context.Context, app string) (Reads, error)
	BoundAt func(ctx context.Context, worktree string) (Bound, bool)
	// OrcaExec builds the runner for an Orca binary named by --config
	// (delivery.orca_bin, or "orca" for PATH). Nil means the real one.
	OrcaExec func(bin string) orcaterm.Runner
	// HostReads builds the reads for --config: the host key's own client,
	// never the factory's ambient one. Nil means the real one.
	HostReads func(f *cmdutil.Factory, cfg *hostpoller.Config, key string) (Reads, error)
}

func defaultEnv(f *cmdutil.Factory) Env {
	return Env{
		Orca: orcaterm.Exec("orca", 15*time.Second),
		Now:  time.Now,
		Reads: func(ctx context.Context, app string) (Reads, error) {
			client, err := f.GraphQLClient()
			if err != nil {
				return nil, err
			}
			return graphReads{client: client, app: app}, nil
		},
		BoundAt: BoundAt,
	}
}

// BoundAt reads the binding in worktree's git directory. Exported for the
// team health sweep (#2027), which must never touch a worktree whose worker
// has no binding.
func BoundAt(ctx context.Context, worktree string) (Bound, bool) {
	if !filepath.IsAbs(worktree) {
		return Bound{}, false
	}
	raw, err := exec.CommandContext(ctx, "git", "-C", worktree, "rev-parse", "--absolute-git-dir").Output()
	if err != nil {
		return Bound{}, false
	}
	data, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(raw)), bindingFileName)) // #nosec G304 — the worktree's own git dir
	if err != nil {
		return Bound{}, false
	}
	var b struct {
		WorkerID   string `json:"workerId"`
		WorkerName string `json:"workerName"`
		AppID      string `json:"appId"`
	}
	if json.Unmarshal(data, &b) != nil || b.WorkerID == "" {
		return Bound{}, false
	}
	return Bound{WorkerID: b.WorkerID, WorkerName: b.WorkerName, AppID: b.AppID}, true
}

func newCmdStatus(f *cmdutil.Factory, env Env) *cobra.Command {
	var all bool
	var configPath string
	cmd := &cobra.Command{
		Use:   "status (<worker|terminal-id> | --all) [--config <host.yaml>]",
		Short: "Classify a worker's Orca terminal as busy|idle|locked|dark",
		Long: `Reads the terminal of one worker (or of every active worker of the App) and
says whether it is safe to push a line into it. Orca is the terminal app this
team runs its workers in; this command works only on the host that runs Orca
and needs the Orca CLI (` + "`orca`" + `) on PATH (or delivery.orca_bin with --config).

Checking that Orca is reachable: run it with a name no worker has, for example

  hadron orca terminal status no-such-worker

Once the arguments are accepted, Orca is listed before it looks anything else
up. Exit 10 means Orca is not reachable; exit 4 (no such worker or terminal)
means Orca answered. Exits 2 and 3 (bad arguments, a bad --config file or key
file) are refused before Orca is listed, so they say nothing about Orca. Exit 10
covers all of these: ` + "`orca`" + ` is not on PATH, the Orca app is
not running, or Orca did not answer in time (15 seconds). A name that matches
no terminal id is then looked up among the App's workers, so this check also
needs your usual sign-in and App.

To check every active worker's terminal at once, run

  hadron orca terminal status --all

It reads every
active worker's terminal, so use the single-name check above when you only need
to know whether Orca answers.

What it reads and writes. It types nothing and acknowledges nothing. It reads
the terminal's screen from Orca and the App's workers from the server. When a
terminal looks idle it also reads the server's tickers and due wakes (the dark
rule below). That due-wake read is a preview: it reserves no wake budget,
withholds no due wakes and posts no budget notice. It delivers no wake and
cannot be acknowledged. The server must support dueWakes(preview), which a server
released after 2026-11-08 does; rejection fails closed without a spending retry.
An App-key due-wake read is recorded once the server answers it (which key, how many workers,
when); a refused one is not recorded. With --config, the ticker and
subscription reads are made with the host key and each is recorded as a
host-key use, refusals included; the workers read is not recorded.

Classifies one worker's terminal (found by the worker's session binding in its
worktree, or taken directly by terminal id) as the versioned terminal-status@1
contract:

  status  busy   a turn is running
          idle   an empty prompt, safe to push one line
          locked an identifiable block (reason menu_or_question, or rate_limited
                 for a usage-limit screen: waiting on a reset, see resetAt), no
                 rendered screen from Orca (no_screen), several agent terminals
                 bound to one worker (multiple_terminals) or, fail closed, a
                 real screen no rule recognizes (reason unrecognized)
          dark   broken: a ticker owed this worker a turn and none came
                 (no_turn_for_due_ticker), or no terminal / a bare shell / no
                 agent (no_terminal, bare_shell, no_agent)
  prompt  empty | not_empty | menu | unknown   (the terminal-level fact)

A usage limit whose reset time has passed no longer reads rate_limited. When a
Claude Code screen's newest output is that 429 error block, above an empty
composer box, the finished turn counts as idle (a running-turn line still reads
busy). Orca reports the draft "R" there, the first letter of Claude Code's
"Resend your message to try again" placeholder, and the box reads empty; a
person who typed exactly "R" on such a screen reads the same. Any other draft
holds. team push and team host run do not apply this and still hold on it.

Precedence: locked, then busy, then dark, then idle. A worker with nothing due
is never dark. Push only when prompt is empty and status is idle or dark. dark
is this command's own classification of a terminal, not an alarm the platform
raised.

Output. With --json the keys are: contract, worker, terminal, status, prompt,
reason, lastTurnAt, checkedAt, resetAt; every key is always present, null when
it does not apply (worker is null for a terminal bound to no worker; reason is
set only for locked and dark; resetAt is set only for rate_limited, in UTC, and
null when the screen shows no parsable reset time). One worker with --json prints one object:

  {"contract":"terminal-status@1","worker":"Joshua","terminal":"term_50a6","status":"idle","prompt":"empty","reason":null,"lastTurnAt":"2026-10-29T15:54:00Z","checkedAt":"2026-10-29T16:31:40Z","resetAt":null}

--all with --json prints one array, one entry per active worker of the App:

  [{"contract":"terminal-status@1","worker":"Ada","terminal":"term_7c1e","status":"locked","prompt":"menu","reason":"menu_or_question","lastTurnAt":null,"checkedAt":"2026-10-29T16:31:40Z","resetAt":null}]

--all without --json prints one text line per worker: "<worker> <status>
(<reason>): <detail>", where " (<reason>)" is left out when reason is null and
": <detail>" when there is no detail. A usage-limit screen reads "<worker>
locked (rate_limited, until 08:45Z)"; when the screen's time carries no UTC
offset it is read as the host's local time and the line adds ", read as the
host's local time". One banner states its zone nowhere but is known: z.ai's
code [1308], whose time is read as UTC+8. The detail (the ticker and due time
behind a dark, or why a read was refused) is text mode only and never part of
the JSON.

Terms used above:
  ticker: a named wake schedule with a cadence, owned by the App and
          subscribed to by workers.
  tick: a moment at which a ticker may wake its subscribers.
  wake: all the reasons a worker is due, merged into one; it stays due until
          acknowledged.
  App key: an App's API key. host key: an App key that carries host:operate; it
          reaches one App and one host.
  attention:deliver: the App-key scope for reading and acknowledging due wakes
          in the key's own App.

Each tick is aged by its own oldest unanswered tick (the server's per-reason
tickDueAt), so a tick merged with a mention, a task or another ticker's tick in
one wake is judged on its own. A tick the server gives no such time for (an
older server, or withheld), a malformed one, or no ticker is no evidence either
way: an otherwise-idle worker then fails closed to locked/unrecognized.

--config <host.yaml> is for an unattended run on the host (cron, systemd): the
same file as ` + "`team host run --config`" + `. Orca is delivery.orca_bin when set
(absolute) and it resolves, else orca on PATH (a stale path falls back). The server is read with the host's App key from
key_file (mode 0600 or tighter; never HADRON_TOKEN, the token store or an
environment variable), with no session. The key is never put in the Orca
subprocess's argv or environment, and never printed. The App is the file's, so
--app is refused with --config (exit 2); --all then covers only the App's
active workers this file configures. A bad file or relative orca_bin is exit 2;
a missing or too-open key file is exit 3, before Orca is listed.

With --config the dark rule needs two reads from the host key, and both reads
must pass: the tickers and their subscriptions (the host:operate scope) and the
due wakes (the attention:deliver scope). If either is refused, an idle worker
fails closed (locked/unrecognized). The ticker and subscription reads are each
recorded as a host-key use, refusals included; an answered due-wake read is
recorded in the wake-read record, a refused one is not recorded; the due-wake
read is not the only record. The key reads due
wakes only for the workers its own host's registration lists, so a configured
worker the registration does not list is not judged: it fails closed.
attention:deliver grants nothing beyond due wakes and their acknowledgement,
and a key bound to a session is refused.

Exit 0 whenever a status was produced; the status is in the output. Exit 10
means Orca is not reachable (see above), distinct from a worker with no
terminal, which is dark/no_terminal and exit 0.`,
		Example: `  hadron orca terminal status Joshua
  hadron orca terminal status Joshua --json
  hadron orca terminal status term_50a6 --json
  hadron orca terminal status --all --json
  hadron orca terminal status --all --json --config /etc/hadron/host.yaml`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if all == (len(args) == 1) {
				return exitcode.Newf(exitcode.Usage, "give exactly one of <worker|terminal-id> or --all")
			}
			var host *hostMode
			if cmd.Flags().Changed("config") {
				// Resolved here, not at construction: the flag is parsed now,
				// and a refusal (config, key, orca_bin) comes before Orca is
				// listed so a cron run fails the same way every time.
				h, err := loadHostMode(f, env, configPath, cmd.Flags().Changed("app"))
				if err != nil {
					return err
				}
				host, env = h, h.env
			}
			return runStatus(cmd.Context(), f, env, args, all, host)
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "every active worker of the App: one JSON array")
	cmd.Flags().StringVar(&configPath, "config", "", "host configuration `file` (the one team host run --config reads): read the server with its host key, run Orca from delivery.orca_bin")
	return cmd
}

// target is one worker (or an unbound terminal) to report on.
type target struct {
	worker Worker // ID may be "" for a terminal not bound to a worker
	term   *orcaterm.Terminal
}

func runStatus(ctx context.Context, f *cmdutil.Factory, env Env, args []string, all bool, host *hostMode) error {
	client := orcaterm.NewClient(env.Orca)
	terms, err := client.List(ctx)
	if err != nil {
		return exitcode.Newf(exitcode.OrcaUnreachable, "Orca is not reachable on this host: `hadron orca` reads Orca terminals and needs the Orca CLI and app here")
	}
	bound := newBindings(ctx, env, terms)
	var targets []target
	var reads Reads
	var pinnedApp string // a terminal chosen by id is judged against its own App
	var scope string     // which App answered, for text mode (the review's ambient-scope rule)
	needReads := func() (Reads, error) {
		if reads != nil {
			return reads, nil
		}
		if host != nil {
			// The key is the host's own: one App, the file's. The ambient App
			// context and a terminal's binding do not apply (a binding to
			// another App is judged here and fails closed).
			r, err := env.Reads(ctx, host.cfg.App)
			if err != nil {
				return nil, api.MapError(err)
			}
			reads, scope = r, "App "+host.cfg.App+" (from --config "+host.path+")"
			return r, nil
		}
		app, source, err := resolveApp(f, bound.all, pinnedApp)
		if err != nil {
			return nil, err
		}
		r, err := env.Reads(ctx, app)
		if err != nil {
			return nil, api.MapError(err)
		}
		reads, scope = r, "App "+app+" ("+source+")"
		return r, nil
	}
	switch {
	case all:
		r, err := needReads()
		if err != nil {
			return err
		}
		ws, err := r.Workers(ctx)
		if err != nil {
			return err
		}
		for _, w := range ws {
			// A host's sweep covers the workers this host is configured for:
			// the same matcher delivery uses.
			if host != nil && host.cfg.RefFor(w.ID, w.URN, w.Name) == "" {
				continue
			}
			targets = append(targets, target{worker: w})
		}
	default:
		arg := strings.TrimSpace(args[0])
		if t := terminalByHandle(terms, arg); t != nil {
			w := Worker{}
			if b, ok := bound.of(*t); ok {
				w = Worker{ID: b.WorkerID, Name: b.WorkerName}
				pinnedApp = b.AppID
			}
			targets = append(targets, target{worker: w, term: t})
			break
		}
		r, err := needReads()
		if err != nil {
			return err
		}
		ws, err := r.Workers(ctx)
		if err != nil {
			return err
		}
		var found *Worker
		for i := range ws {
			if strings.EqualFold(ws[i].Name, arg) || ws[i].ID == arg {
				found = &ws[i]
			}
		}
		if found == nil {
			return exitcode.Newf(exitcode.NotFound, "no such active worker or terminal (the name given is not shown)")
		}
		targets = append(targets, target{worker: *found})
	}

	results := make([]ts.Result, len(targets))
	var idle []int
	for i, tg := range targets {
		results[i] = observe(ctx, client, env, terms, bound, tg)
		if results[i].Status == ts.Idle {
			idle = append(idle, i)
		}
	}
	if len(idle) > 0 {
		applyDarkRule(ctx, env, needReads, host, targets, results, idle)
	}

	if scope != "" && !f.JSON {
		if _, err := fmt.Fprintln(f.IOStreams.ErrOut, "scope:", output.SafeCell(scope)); err != nil {
			return err
		}
	}
	var dto any = results
	if f.JSON && !all {
		dto = results[0]
	}
	return output.Write(f.IOStreams, f.JSON, dto, func(w io.Writer) error {
		for _, r := range results {
			if _, err := fmt.Fprintln(w, textLine(r)); err != nil {
				return err
			}
		}
		return nil
	})
}

// bindings reads terminals' worktree bindings (one git call each) only when
// asked, and each at most once: a terminal chosen by id needs its own, while a
// name, --all and the App fallback need every terminal's (cli#3465).
type bindings struct {
	ctx   context.Context
	env   Env
	terms []orcaterm.Terminal
	read  map[string]bool  // handle -> its binding was read
	got   map[string]Bound // handle -> binding, for the bound ones
}

func newBindings(ctx context.Context, env Env, terms []orcaterm.Terminal) *bindings {
	return &bindings{ctx: ctx, env: env, terms: terms, read: map[string]bool{}, got: map[string]Bound{}}
}

// of is t's binding, reading it if it was not read yet.
func (b *bindings) of(t orcaterm.Terminal) (Bound, bool) {
	if !b.read[t.Handle] {
		b.read[t.Handle] = true
		if bd, ok := b.env.BoundAt(b.ctx, t.WorktreePath); ok {
			b.got[t.Handle] = bd
		}
	}
	bd, ok := b.got[t.Handle]
	return bd, ok
}

// all is every terminal's binding by handle, reading those not read yet.
func (b *bindings) all() map[string]Bound {
	for _, t := range b.terms {
		b.of(t)
	}
	return b.got
}

// resolveApp is the App a read without --config answers in: the terminal's own
// binding when one was chosen by id (pinned), else --app or the App context,
// else the one App the host's bindings name. source says which, for text mode.
// The bindings are read only for that last fallback.
func resolveApp(f *cmdutil.Factory, bindingsByHandle func() map[string]Bound, pinned string) (app, source string, err error) {
	app, err = f.App()
	if err != nil {
		return "", "", err
	}
	source = "from the App context"
	if f.AppFlag != "" {
		source = "from --app"
	}
	if pinned != "" {
		app, source = pinned, "from the terminal's worker-session binding"
	}
	if app == "" {
		// Terminals bound to several Apps make the fallback ambiguous:
		// never pick one by map order.
		apps := map[string]bool{}
		for _, b := range bindingsByHandle() {
			if b.AppID != "" {
				apps[b.AppID] = true
			}
		}
		switch len(apps) {
		case 0:
		case 1:
			for a := range apps {
				app, source = a, "from a worker-session binding"
			}
		default:
			return "", "", exitcode.Newf(exitcode.Usage, "terminals on this host are bound to more than one App: pass --app")
		}
	}
	if app == "" {
		return "", "", exitcode.Newf(exitcode.Usage, "no App: pass --app, or run where a worker-session binding names one")
	}
	return app, source, nil
}

func terminalByHandle(terms []orcaterm.Terminal, arg string) *orcaterm.Terminal {
	for i := range terms {
		if terms[i].Handle == arg {
			return &terms[i]
		}
	}
	return nil
}

// textLine is one line per worker: "Joshua idle", "Joshua dark (reason)".
func textLine(r ts.Result) string {
	// Worker names, handles and detail are foreign text (the server's, a
	// refusal's, Orca's): none reaches the terminal raw.
	name := r.Worker
	if name == "" {
		name = r.Terminal
	}
	line := fmt.Sprintf("%s %s", output.SafeCell(name), r.Status)
	if r.Reason != nil {
		note := string(*r.Reason)
		if r.ResetAt != nil {
			// A reset time is machine-parsed digits, never screen text.
			note += ", until " + r.ResetAt.UTC().Format("15:04") + "Z"
			if r.ResetAssumedLocal {
				note += ", read as the host's local time"
			}
		}
		line += " (" + note + ")"
	}
	if r.Detail != "" {
		line += ": " + output.SafeCell(r.Detail)
	}
	return line
}

// observe reads one target's terminal. A worker's terminal is the one in a
// worktree whose binding names the worker.
func observe(ctx context.Context, client *orcaterm.Client, env Env, terms []orcaterm.Terminal, bound *bindings, tg target) ts.Result {
	now := env.Now()
	res := ts.Result{Worker: tg.worker.Name, Prompt: ts.PromptUnknown, CheckedAt: now}
	own := []orcaterm.Terminal{}
	if tg.term != nil {
		own = append(own, *tg.term)
	} else {
		for _, t := range terms {
			if b, ok := bound.of(t); ok && b.WorkerID == tg.worker.ID {
				own = append(own, t)
			}
		}
	}
	if len(own) == 0 {
		res.Status, res.Reason = ts.Dark, reasonPtr(ts.NoTerminal)
		return res
	}
	pick, multiple := readOwn(ctx, client, now, own)
	if multiple {
		res.Terminal = "" // ambiguous: no single terminal to name
		res.Status, res.Prompt, res.Reason = ts.Locked, ts.PromptUnknown, reasonPtr(ts.MultipleTerminals)
		res.Detail = "more than one agent terminal is bound to this worker"
		return res
	}
	res.Terminal = pick.t.Handle
	res.Status, res.Prompt, res.LastTurnAt = pick.obs.Status, pick.obs.Prompt, pick.obs.LastTurnAt
	res.ResetAt, res.ResetAssumedLocal = pick.obs.ResetAt, pick.obs.ResetAssumedLocal
	if pick.obs.Reason != "" {
		res.Reason = reasonPtr(pick.obs.Reason)
	}
	res.Detail = pick.obs.Detail
	return res
}

// seen is one terminal as read: its screen and how it classifies.
type seen struct {
	t   orcaterm.Terminal
	sc  *orcaterm.Screen
	obs orcaterm.Observation
}

// readOwn reads and classifies each of a worker's terminals (own is never
// empty) and picks the one to report. Agents outrank shells, since a worktree
// may also hold a plain shell; more than one agent terminal is ambiguous
// (multiple), and then no pick is meaningful.
func readOwn(ctx context.Context, client *orcaterm.Client, now time.Time, own []orcaterm.Terminal) (pick seen, multiple bool) {
	var all []seen
	for _, t := range own {
		sc := client.ReadScreen(ctx, t.Handle)
		all = append(all, seen{t, sc, orcaterm.Classify(t, sc, now)})
	}
	var agents []seen
	for _, s := range all {
		if s.obs.Reason != ts.BareShell {
			agents = append(agents, s)
		}
	}
	switch {
	case len(agents) > 1:
		return seen{}, true
	case len(agents) == 1:
		return agents[0], false
	}
	return all[0], false
}

// reasonPtr is a reason as the contracts carry it: a pointer, null when none.
// Both terminal-status@1 and the probe contracts use it.
func reasonPtr[R ~string](r R) *R { return &r }

// applyDarkRule turns a terminal that looks idle into dark when a ticker owed
// its worker a turn and none came. Only the due-wake evidence counts. When the
// evidence cannot be read, or the server refuses it for this caller, an idle
// worker is never reported idle: it fails closed to locked/unrecognized, with
// the cause in the local detail. A busy or locked worker keeps its status.
func applyDarkRule(ctx context.Context, env Env, needReads func() (Reads, error), host *hostMode, targets []target, results []ts.Result, idle []int) {
	fail := func(err error) {
		for _, i := range idle {
			results[i].Status, results[i].Reason = ts.Locked, reasonPtr(ts.Unrecognized)
			results[i].Detail = "due-wake evidence unavailable: " + errText(err)
		}
	}
	var ids []string
	for _, i := range idle {
		if id := targets[i].worker.ID; id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return // terminals bound to no worker: no ticker evidence exists
	}
	reads, err := needReads()
	if err != nil {
		fail(err)
		return
	}
	if host != nil {
		// A worker the configured App does not list (a terminal bound to
		// another App) has no evidence here: fail it closed, never idle.
		ws, err := reads.Workers(ctx)
		if err != nil {
			fail(err)
			return
		}
		in := map[string]bool{}
		for _, w := range ws {
			in[w.ID] = true
		}
		kept := idle[:0:0]
		for _, i := range idle {
			if id := targets[i].worker.ID; id != "" && !in[id] {
				results[i].Status, results[i].Reason = ts.Locked, reasonPtr(ts.Unrecognized)
				results[i].Detail = "worker is not an active worker of the configured App"
				continue
			}
			kept = append(kept, i)
		}
		if idle = kept; len(idle) == 0 {
			return
		}
	}
	subs, err := reads.Subscriptions(ctx)
	if err != nil {
		fail(err)
		return
	}
	due, err := reads.DueTicks(ctx, ids)
	if err != nil {
		fail(err)
		return
	}
	now := env.Now()
	for _, i := range idle {
		id := targets[i].worker.ID
		if id == "" {
			continue
		}
		if dark, detail := ts.IsDark(now, subs[id], due[id]); dark {
			results[i].Status, results[i].Reason, results[i].Detail = ts.Dark, reasonPtr(ts.NoTurnForDueTicker), detail
		}
	}
}

func errText(err error) string {
	var coded *exitcode.CodedError
	if errors.As(err, &coded) {
		return coded.Err.Error()
	}
	return err.Error()
}
