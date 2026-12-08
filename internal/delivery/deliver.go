package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hadron-memory/hadron-cli/internal/orcaterm"
)

// AckTimeout bounds one acknowledgement or hold report, which is sent even
// while stopping.
const AckTimeout = 30 * time.Second

// DefaultBudget is the expiry budget: everything after the screen checks
// must fit inside the proof's remaining life — a send with --wait-submit
// and a confirm read (one orca call bound each), the record write, and the
// ack — plus slack. A proof with less left is re-read, not typed on. This
// narrows the stale-proof window; it does not close it (network delay, a
// slow server), and a stale ack after a confirmed send is reconciled from
// the record, never re-typed.
const DefaultBudget = 2*orcaterm.CallTimeout + AckTimeout + 30*time.Second

// Terminals is the orca surface delivery uses; *orcaterm.Client is one.
type Terminals interface {
	List(ctx context.Context) ([]orcaterm.Terminal, error)
	ReadScreen(ctx context.Context, handle string) *orcaterm.Screen
	Send(ctx context.Context, handle, text string, o orcaterm.SendOptions) orcaterm.Receipt
}

// Recipient is a worker registered on this host, as the poller's latest
// registration resolved it.
type Recipient struct {
	WorkerID string
	Name     string
	// TUI is the agent interface its terminal must show ("claude" or
	// "codex"), when the host knows it. Empty means the screen's own family
	// and Orca's agent identity must agree instead.
	TUI string
	// Worktrees are its registered worktrees, absolute.
	Worktrees []string

	// resolvedBy is set by Deliver once the terminal is found (Event).
	resolvedBy string
}

// Capabilities are what has been PROVEN on a scratch terminal, per TUI
// family. Until proven, the path it would enable holds instead.
type Capabilities struct {
	// EnterOnly: an Enter-only send submits what the composer holds.
	EnterOnly map[string]bool
	// Clear: ClearKeys empties the family's composer.
	Clear map[string]bool
}

// Proven is what the 2026-10-18 scratch terminal proved on Claude Code
// 2.1.303 and Codex CLI 0.163.0 (cli#907; hadron-dev-team-joshua:work:
// cli907-scratch-terminal-evidence-2026-10-18): Enter alone submits an
// existing composer, and ClearKeys empties one, multi-line included.
func Proven() Capabilities {
	return Capabilities{
		EnterOnly: map[string]bool{"claude": true, "codex": true},
		Clear:     map[string]bool{"claude": true, "codex": true},
	}
}

// ClearKeys empties a composer holding leftover: one Backspace per rune.
// It does nothing to an empty composer, so a human who empties it between
// our read and our send loses nothing. Never Ctrl+C: ONE on an empty Codex
// composer quits Codex. Never Ctrl+U (one line only) or Esc Esc (Claude
// opens its Rewind dialog on an empty composer).
func ClearKeys(leftover string) string {
	return strings.Repeat("\x7f", utf8.RuneCountInString(leftover))
}

// Kind is a delivery's outcome.
type Kind string

const (
	Delivered  Kind = "delivered"  // typed and confirmed
	Reconciled Kind = "reconciled" // acknowledged from a confirmed record, nothing typed
	Held       Kind = "held"       // left due with a reason; reported to S5 unless Unreported (#940)
	Deferred   Kind = "deferred"   // left due: try again next time
	Skipped    Kind = "skipped"    // left due, without a hold (no terminal, lock busy)
	Failed     Kind = "error"      // a contract or transport error; left due
)

// Outcome is what one Deliver did. Reason is a code; nothing here carries
// text, a proof or screen content.
type Outcome struct {
	Kind     Kind
	Reason   string
	Terminal string
	// AckPending: delivered and recorded, but the ack did not land; the
	// record reconciles it next time without typing.
	AckPending bool
	// Unreported: Held, but the server was not told (ErrHoldUnavailable).
	// No server hold, episode, alarm or escalation exists for it.
	Unreported bool
	// Code is the server's error code behind a failed ack (cli#3300): a
	// KnownCode or empty, never message text.
	Code string
}

// Event is one line of what delivery did, for the operator.
type Event struct {
	Time     time.Time
	Worker   string
	WorkerID string
	Span     string
	Kind     Kind
	Reason   string
	Terminal string
	// ResolvedBy says where the recipient terminal's agent family came
	// from: "identity" (Orca's agent identity) or "screen" (Orca reported
	// none, and the screen showed one). Empty before a terminal is found. A
	// diagnostic code only (cli#906): it grants nothing.
	ResolvedBy string
	// Wake: the event is a tick or task wake's (cli#906 row 1), not a
	// batch's. Span is then reason counts.
	Wake bool
	// Unreported: a hold the server was not told about (cli#940).
	Unreported bool
	// Code: the server's error code behind a failed ack, a KnownCode or
	// empty; never message text (cli#3300).
	Code string
}

// Deliverer delivers batches into Orca terminals.
type Deliverer struct {
	Server  Server
	Orca    Terminals
	Records *Records
	// LockDir holds the per-worker locks shared with C2.
	LockDir string
	Caps    Capabilities
	// Bound is the worker a worktree's session binding names, or "".
	Bound func(worktree string) string
	// Registered lists every registered worker's directories, for the
	// plain-directory claim checks (cli#1989). nil: only the recipient.
	Registered func() Registered
	// ProcessGone says no process has a pid (ESRCH and nothing else); nil is
	// the host's real test. A seam for the claim liveness tests.
	ProcessGone func(pid int) bool
	Now         func() time.Time
	Budget      time.Duration
	Emit        func(Event)

	// Wakes acknowledges wake proofs; nil leaves wakes unacknowledged.
	Wakes       WakeServer
	WakeRecords *WakeRecords
	// AckMixed is set only once A′ (hadron-server issue #2072, PR #2102) is verified
	// deployed: a wake carrying a MENTION, or naming channels, may then be
	// acknowledged once all its TICK and TASK reasons are typed. Off, C1
	// acknowledges only a proof with no MENTION reason and no channels.
	AckMixed bool
	// StopDrops is the dropped-halt outbox (hadron-cli#1629). nil records
	// nothing, and a drop is then logged as unrecorded.
	StopDrops *StopOutbox
	// StallRecords holds verify-then-wake verdicts (hadron-cli#3740),
	// host-side only. nil refuses every stall check.
	StallRecords *StallRecords

	mu sync.Mutex
	// reported is the last hold reason reported per batch, so a hold is
	// reported once per change, not every poll.
	reported map[string]string
	// screens is the last screen read per terminal and the lastOutputAt the
	// list showed with it (#2181). It may keep a delivery held or deferred
	// while the terminal is quiet; it never lets one be typed (see
	// typeLine).
	screens map[string]screenMemo
	// retyped marks a (worker, covered-prefix record, batch) already typed once
	// more after a refused partial ack (cli#3300). It holds the once-only
	// promise even when the record of that retype could not be written. Every
	// reconcile drops a worker's marks whose record is gone, so it is bounded by
	// the records on disk. It lives for the process: a restart resets it.
	retyped map[retypeKey]bool
}

type screenMemo struct {
	stamp string
	sc    *orcaterm.Screen
	at    time.Time
}

// ScreenMemoLife bounds a remembered screen: a stamp is milliseconds and
// Orca does not promise it moves on every composer edit, so a held line is
// read again at least this often however quiet the terminal looks (#2181).
const ScreenMemoLife = 2 * time.Minute

// freshLister and sharedLister are what a Terminals that shares its list
// (SharedList) offers beyond List.
type freshLister interface {
	ListFresh(ctx context.Context) ([]orcaterm.Terminal, error)
}

type sharedLister interface {
	ListShared(ctx context.Context) ([]orcaterm.Terminal, bool, error)
}

// screenOf is t's screen. With cacheOK, a screen read before and a list
// stamp that has not moved since (new output moves it) is returned without
// another `orca` process, and cached says so. A row with no stamp is always
// read.
func (d *Deliverer) screenOf(ctx context.Context, t orcaterm.Terminal, cacheOK bool) (sc *orcaterm.Screen, cached bool) {
	if cacheOK && t.LastOutputAt != "" {
		d.mu.Lock()
		m, ok := d.screens[t.Handle]
		d.mu.Unlock()
		if ok && m.stamp == t.LastOutputAt && d.Now().Sub(m.at) < ScreenMemoLife {
			return m.sc, true
		}
	}
	sc = d.Orca.ReadScreen(ctx, t.Handle)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.screens == nil {
		d.screens = map[string]screenMemo{}
	}
	if t.LastOutputAt != "" && sc != nil {
		d.screens[t.Handle] = screenMemo{t.LastOutputAt, sc, d.Now()}
	} else {
		delete(d.screens, t.Handle)
	}
	return sc, false
}

func (d *Deliverer) forgetScreen(handle string) {
	d.mu.Lock()
	delete(d.screens, handle)
	d.mu.Unlock()
}

// prune drops the screens of terminals the list no longer shows.
func (d *Deliverer) pruneScreens(terms []orcaterm.Terminal) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.screens) == 0 {
		return
	}
	live := make(map[string]bool, len(terms))
	for _, t := range terms {
		live[t.Handle] = true
	}
	for h := range d.screens {
		if !live[h] {
			delete(d.screens, h)
		}
	}
}

// New builds a Deliverer with the production defaults.
func New(server Server, orca Terminals, stateDir string) *Deliverer {
	return &Deliverer{
		Server: server, Orca: orca,
		Records:      &Records{Dir: filepath.Join(stateDir, "delivery", "records")},
		WakeRecords:  &WakeRecords{Dir: filepath.Join(stateDir, "delivery", "wakes")},
		StopDrops:    &StopOutbox{Dir: StopOutboxDir(stateDir)},
		StallRecords: &StallRecords{Dir: StallRecordsDir(stateDir)},
		LockDir:      filepath.Join(stateDir, "delivery", "locks"),
		Bound:        BoundWorker, Now: time.Now, Budget: DefaultBudget,
		Caps: Proven(),
	}
}

func (d *Deliverer) emit(b Batch, r Recipient, o Outcome) Outcome {
	if d.Emit != nil {
		d.Emit(Event{Time: d.Now().UTC(), Worker: r.Name, WorkerID: r.WorkerID, Span: b.Span(), Kind: o.Kind, Reason: o.Reason, Terminal: o.Terminal, ResolvedBy: r.resolvedBy, Unreported: o.Unreported, Code: o.Code})
	}
	return o
}

func batchKey(b Batch) string {
	if b.BatchKey != "" {
		return b.BatchKey
	}
	return recordName(b.Ranges)
}

// hold reports a hold once per (batch, reason) change. A server without the
// hold report (ErrHoldUnavailable) leaves it Held and unreported, and
// uncached, so a later step reports it.
func (d *Deliverer) hold(ctx context.Context, b Batch, r Recipient, reason, terminal string) Outcome {
	key := batchKey(b)
	d.mu.Lock()
	if d.reported == nil {
		d.reported = map[string]string{}
	}
	same := d.reported[key] == reason
	d.mu.Unlock()
	if !same {
		hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), AckTimeout)
		err := d.Server.Hold(hctx, b.ID, reason, terminal)
		cancel()
		if errors.Is(err, ErrHoldUnavailable) {
			return d.emit(b, r, Outcome{Kind: Held, Reason: reason, Terminal: terminal, Unreported: true})
		}
		if err != nil {
			return d.emit(b, r, Outcome{Kind: Failed, Reason: "hold-report-failed:" + reason, Terminal: terminal})
		}
		d.mu.Lock()
		d.reported[key] = reason
		d.mu.Unlock()
	}
	return d.emit(b, r, Outcome{Kind: Held, Reason: reason, Terminal: terminal})
}

func (d *Deliverer) forget(b Batch) {
	d.mu.Lock()
	delete(d.reported, batchKey(b))
	d.mu.Unlock()
}

// Deliver carries one batch to its recipient's terminal, under the worker's
// lock. The order is the design (cli#907 attach §2 and deltas 2–4):
// reconcile confirmed records first (never type what was confirmed), check
// the batch and the proof's remaining life, find exactly one agent terminal
// in a registered worktree with a matching binding, judge its composer under
// R2 and its liveness, then send, confirm, record, and ack.
func (d *Deliverer) Deliver(ctx context.Context, b Batch, r Recipient) Outcome {
	var out Outcome
	err := WithWorkerLock(d.LockDir, r.WorkerID, func(stillOwner func() bool) error {
		out = d.deliverLocked(ctx, b, r, stillOwner)
		return nil
	})
	if errors.Is(err, ErrBusy) {
		return d.emit(b, r, Outcome{Kind: Skipped, Reason: "locked"})
	}
	if err != nil {
		return d.emit(b, r, Outcome{Kind: Failed, Reason: "lock"})
	}
	return out
}

func (d *Deliverer) deliverLocked(ctx context.Context, b Batch, r Recipient, stillOwner func() bool) Outcome {
	if b.WorkerID != r.WorkerID {
		return d.emit(b, r, Outcome{Kind: Failed, Reason: "foreign-worker"})
	}
	if err := CheckBatch(b); err != nil {
		return d.emit(b, r, Outcome{Kind: Failed, Reason: "malformed-batch"})
	}
	o, done, stale := d.reconcile(ctx, b, r)
	if done {
		return o
	}
	now := d.Now()
	if now.Before(b.DeliverAfter) {
		return d.emit(b, r, Outcome{Kind: Deferred, Reason: "not-yet-due"})
	}
	if b.ProofExpiresAt.Sub(now) < d.Budget {
		return d.emit(b, r, Outcome{Kind: Deferred, Reason: "proof-near-expiry"})
	}
	if ctx.Err() != nil {
		return d.emit(b, r, Outcome{Kind: Deferred, Reason: "stopping"})
	}
	// A valid batch longer than one argv string can carry cannot be typed
	// through Orca at all. Never truncated: it is left due, and says why.
	if len(b.Text) > orcaterm.MaxSendTextBytes {
		return d.emit(b, r, Outcome{Kind: Failed, Reason: "too-long-to-type"})
	}

	l := line{
		text: b.Text, interrupt: b.Interrupt, busyDeadline: b.BusyDeadline,
		emit: func(o Outcome) Outcome { return d.emit(b, r, o) },
		hold: func(reason, terminal string) Outcome { return d.hold(ctx, b, r, reason, terminal) },
	}
	handle, o, ok := d.typeLine(ctx, l, &r, stillOwner)
	if !ok {
		return o
	}
	fin := context.WithoutCancel(ctx)
	// Confirmed. The record is written even if the lock was lost meanwhile:
	// it is the known outcome, and every deliverer reconciles records before
	// typing.
	d.markRetyped(b, stale)
	if err := d.Records.Put(b, d.Now()); err != nil {
		ok, code := d.ackCode(fin, b, nil)
		return d.emit(b, r, Outcome{Kind: Delivered, Reason: "record-failed", Terminal: handle, AckPending: !ok, Code: code})
	}
	d.forget(b)
	if ok, code := d.ackCode(fin, b, nil); !ok {
		return d.emit(b, r, Outcome{Kind: Delivered, Reason: "ack-pending", Terminal: handle, AckPending: true, Code: code})
	}
	_ = d.Records.Delete(b.WorkerID, b.Ranges)
	// A retype after a refused partial ack: the prefix's own record is
	// covered by this full ack too (cli#3300).
	for _, m := range stale {
		_ = d.Records.Retire(b.WorkerID, m, b.Ranges)
	}
	return d.emit(b, r, Outcome{Kind: Delivered, Terminal: handle})
}

// refusalCodes are the codes of a server that ANSWERED the partial ack with a
// refusal of it (cli#3300): the only failures after which the batch is typed
// once more. BAD_USER_INPUT is the input the server will not take. Anything
// else is retried, never retyped: server-refused is any other GraphQL error,
// transient server faults included, as are a transport
// class, an auth failure, a stale proof (a fresh one comes next pass) and no
// code at all.
var refusalCodes = map[string]bool{"BAD_USER_INPUT": true}

// ackCode acknowledges a batch, bounded: true when it landed (or had already). On failure it names why: the error's declared
// DeliveryCode when it is in the known vocabulary, else empty. Never the
// error's text (cli#3300).
func (d *Deliverer) ackCode(ctx context.Context, b Batch, through []Through) (bool, string) {
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), AckTimeout)
	defer cancel()
	res, err := d.Server.Ack(actx, b.ID, through)
	if err != nil {
		var coded interface{ DeliveryCode() string }
		if errors.As(err, &coded) && KnownCode(coded.DeliveryCode()) {
			return false, coded.DeliveryCode()
		}
		return false, ""
	}
	return res == Acked || res == Unchanged, ""
}

// reconcile acks what confirmed records prove, with no typing. done is true
// when the batch needs nothing further this time. stale are the records of a
// covered prefix whose partial ack was refused: the batch is then typed once
// more and full-acked, and these are retired with that ack.
func (d *Deliverer) reconcile(ctx context.Context, b Batch, r Recipient) (o Outcome, done bool, stale []Record) {
	recs, err := d.Records.List(b.WorkerID)
	if err != nil {
		return d.emit(b, r, Outcome{Kind: Failed, Reason: "records-unreadable"}), true, nil
	}
	// recs is the worker's whole record set (Records.List's contract), and d.mu
	// is not held here: Deliver never takes it around reconcile, and each mark
	// helper locks and unlocks on its own.
	d.pruneRetyped(b.WorkerID, recs)
	cover := Reconcile(b, recs)
	switch {
	case cover.Full:
		if ok, code := d.ackCode(ctx, b, nil); !ok {
			return d.emit(b, r, Outcome{Kind: Failed, Reason: "reconcile-ack-failed", Code: code}), true, nil
		}
		// The ack covered this batch's messages only: a matched record
		// keeps whatever else it confirmed.
		// Any other record naming these messages (a covered prefix whose
		// partial ack was refused and then retyped, cli#3300) is retired too.
		for _, m := range recs {
			if recordTouches(m, b.Ranges) {
				_ = d.Records.Retire(b.WorkerID, m, b.Ranges)
			}
		}
		d.forget(b)
		return d.emit(b, r, Outcome{Kind: Reconciled}), true, nil
	case len(cover.Through) > 0:
		// A covered prefix: ack exactly it; the rest arrives as the next
		// batch. A refused entry rolls the whole ack back on the server, so
		// on failure nothing moved and the record stays.
		ok, code := d.ackCode(ctx, b, cover.Through)
		if ok {
			d.forget(b)
			return d.emit(b, r, Outcome{Kind: Reconciled, Reason: "covered-prefix"}), true, nil
		}
		// Holger's ruling on #3300 (record decisions:2026-11-27-holger-
		// answer-cli3300-partial-ack-fallback): a refused partial ack is
		// reported, then the whole batch is typed once more and full-acked,
		// so the newer message is never held back for good. The prefix is
		// seen twice, a stated one-time exception to cor:agt:080:12. Only one
		// retype: once typed, a full record exists, and the next pass takes
		// the full-cover branch (ack only) however the full ack fares.
		o = d.emit(b, r, Outcome{Kind: Failed, Reason: "reconcile-ack-failed", Code: code})
		if !refusalCodes[code] || d.alreadyRetyped(b, cover.Matched) {
			// Not a refusal (a timeout, an outage, no code, a server fault, an
			// auth or stale-proof failure), or this prefix was already typed
			// once more: nothing is typed again. The next pass retries.
			return o, true, nil
		}
		return Outcome{}, false, cover.Matched
	}
	return Outcome{}, false, nil
}

// line is what one delivery types, and how its outcomes are reported: a
// batch reports its holds to S5, a wake (cli#906) only logs them.
type line struct {
	text      string
	interrupt bool
	// busyDeadline is when a working or unproven agent stops deferring the
	// line. deadlineRequired: a zero one holds as timing-unavailable rather
	// than typing at once.
	busyDeadline     time.Time
	deadlineRequired bool
	emit             func(Outcome) Outcome
	hold             func(reason, terminal string) Outcome
}

// typeLine finds r's terminal, judges its composer under R2 and its
// liveness, and types l.text. ok is true only when the text was sent and
// provably submitted; otherwise o is the outcome to return. r learns how
// its terminal was found.
func (d *Deliverer) typeLine(ctx context.Context, l line, r *Recipient, stillOwner func() bool) (handle string, o Outcome, ok bool) {
	// First on remembered evidence: a screen read before, whose terminal has
	// shown no output since, may keep the line held or deferred without
	// another `orca` process. It never lets one go out: once the line would
	// be typed, or its composer touched, the evidence is read again (#2181).
	var ev evidence
	ev.cacheOK = true
	handle, o, ok = d.typeLineOn(ctx, l, r, stillOwner, &ev)
	if !ev.needFresh {
		return handle, o, ok
	}
	return d.typeLineOn(ctx, l, r, stillOwner, &evidence{})
}

// evidence says how a typeLine pass may read screens: cacheOK allows a
// remembered one; needFresh is set by a pass that stopped because it would
// have acted on one.
type evidence struct {
	cacheOK   bool
	usedCache bool
	needFresh bool
}

func (d *Deliverer) typeLineOn(ctx context.Context, l line, r *Recipient, stillOwner func() bool, ev *evidence) (handle string, o Outcome, ok bool) {
	term, sc, family, o, ok := d.recipientTerminal(ctx, l, *r, ev)
	if !ok {
		return "", o, false
	}
	// Every later event of this delivery says how the terminal was found.
	r.resolvedBy = "identity"
	if term.Identity() == "" {
		r.resolvedBy = "screen"
	}
	state, leftover := orcaterm.ReadComposerAt(sc, family, d.Now(), OwnPrefixes...)
	enterOnly := false
	switch state {
	case orcaterm.ComposerEmpty:
	case orcaterm.ComposerDraft:
		return "", l.hold(HoldDraft, term.Handle), false
	case orcaterm.ComposerQuestion:
		return "", l.hold(HoldQuestion, term.Handle), false
	case orcaterm.ComposerOwn:
		if ev.usedCache {
			ev.needFresh = true
			return "", Outcome{}, false
		}
		if orcaterm.Normalize(leftover) == orcaterm.Normalize(l.text) {
			// Our current text is already typed: submit it, never retype.
			if !d.Caps.EnterOnly[family] {
				return "", l.hold(HoldNotSubmitted, term.Handle), false
			}
			enterOnly = true
		} else if o, cleared := d.clearOwn(ctx, l, term.Handle, family, leftover, stillOwner); !cleared {
			return "", o, false
		}
	default:
		return "", l.hold(HoldScreenUnknown, term.Handle), false
	}

	if live, _ := orcaterm.IdleProofAt(sc, family, d.Now()); live != orcaterm.Idle {
		// A working (or unproven) agent defers the line, but never past the
		// busy-delay cap: at the deadline a proven-empty composer is typed
		// into, as both agents queue input during a turn.
		if l.deadlineRequired && l.busyDeadline.IsZero() {
			return "", l.hold(HoldTimingUnavailable, term.Handle), false
		}
		if d.Now().Before(l.busyDeadline) {
			return "", l.emit(Outcome{Kind: Deferred, Reason: "busy", Terminal: term.Handle}), false
		}
	}

	if ev.usedCache {
		// Everything so far says send, on a remembered screen: read it again.
		ev.needFresh = true
		return "", Outcome{}, false
	}
	if !stillOwner() || ctx.Err() != nil {
		return "", l.emit(Outcome{Kind: Deferred, Reason: "lock-lost-before-send", Terminal: term.Handle}), false
	}
	// Past this point a send may have happened, and a send cannot be undone:
	// the rest finishes even while stopping, each step bounded.
	fin := context.WithoutCancel(ctx)
	rc := d.Orca.Send(fin, term.Handle, l.text, orcaterm.SendOptions{Interrupt: l.interrupt, EnterOnly: enterOnly})
	d.forgetScreen(term.Handle)
	if !rc.Accepted {
		return "", l.hold(HoldNotSubmitted, term.Handle), false
	}
	if !rc.TurnStarted {
		after := d.Orca.ReadScreen(fin, term.Handle)
		if st, _ := orcaterm.ReadComposer(after, family, OwnPrefixes...); st != orcaterm.ComposerEmpty {
			// Accepted but not provably submitted: no record, never re-typed.
			// The next attempt finds our own leftover.
			return "", l.hold(HoldNotSubmitted, term.Handle), false
		}
	}
	return term.Handle, Outcome{}, true
}

// clearOwn empties a composer holding our own OLDER leftover with
// ClearKeys, and re-reads to prove it empty. Orca has no clear operation
// (hadron-cli:findings:orca-terminal-has-no-clear-operation); a family whose
// clear is not proven holds instead.
func (d *Deliverer) clearOwn(ctx context.Context, l line, handle, family, leftover string, stillOwner func() bool) (Outcome, bool) {
	if !d.Caps.Clear[family] || leftover == "" || !stillOwner() {
		return l.hold(HoldNotSubmitted, handle), false
	}
	rc := d.Orca.Send(ctx, handle, ClearKeys(leftover), orcaterm.SendOptions{NoEnter: true})
	d.forgetScreen(handle)
	if !rc.Accepted {
		return l.hold(HoldNotSubmitted, handle), false
	}
	sc := d.Orca.ReadScreen(ctx, handle)
	if st, _ := orcaterm.ReadComposer(sc, family, OwnPrefixes...); st != orcaterm.ComposerEmpty {
		return l.hold(HoldNotSubmitted, handle), false
	}
	return Outcome{}, true
}

// recipientTerminal finds the one agent terminal for r, looked up fresh: in
// a registered worktree, an agent (never a shell), one of them only, bound
// to r, showing the expected interface.
func (d *Deliverer) recipientTerminal(ctx context.Context, l line, r Recipient, ev *evidence) (orcaterm.Terminal, *orcaterm.Screen, string, Outcome, bool) {
	var none orcaterm.Terminal
	// A shared list may keep a line held; it may not send. A list another
	// delivery made, or a screen remembered, sends the line round again with
	// fresh evidence (typeLine), and that round lists fresh (#2181).
	var terms []orcaterm.Terminal
	var err error
	fl, hasFresh := d.Orca.(freshLister)
	sl, hasShared := d.Orca.(sharedLister)
	switch {
	case hasFresh && !ev.cacheOK:
		terms, err = fl.ListFresh(ctx)
	case hasShared:
		var shared bool
		terms, shared, err = sl.ListShared(ctx)
		ev.usedCache = ev.usedCache || shared
	default:
		terms, err = d.Orca.List(ctx)
	}
	if err != nil {
		return none, nil, "", l.emit(Outcome{Kind: Failed, Reason: "orca-list"}), false
	}
	d.pruneScreens(terms)
	var inTree []orcaterm.Terminal
	for _, t := range terms {
		if inWorktrees(t.WorktreePath, r.Worktrees) {
			inTree = append(inTree, t)
		}
	}
	// A plain directory (no .git) is found by the handle its own terminal
	// recorded, never by path (cli#1989). Worktree rows are untouched.
	plainDir := map[string]string{}
	var plains []string
	for _, w := range r.Worktrees {
		if isPlainDir(w) {
			plains = append(plains, w)
		}
	}
	if len(plains) > 0 {
		c, ok := d.claims(r)
		if !ok {
			// No view of the other workers: neither (b) nor (c) can be
			// judged, so nothing is typed.
			return none, nil, "", l.hold(HoldTerminalClaimed, ""), false
		}
		for _, dir := range plains {
			// Every plain directory's binding names this worker, not only
			// the first one a shared handle resolves through.
			if d.Bound(dir) != r.WorkerID {
				return none, nil, "", l.hold(HoldBindingMismatch, ""), false
			}
			t, reason, handle, ok := d.plainTerminal(terms, dir, r, c)
			if !ok {
				return none, nil, "", l.hold(reason, handle), false
			}
			dup := false
			for _, e := range inTree {
				dup = dup || e.Handle == t.Handle
			}
			if !dup {
				inTree = append(inTree, t)
				plainDir[t.Handle] = dir
			}
		}
	}
	if len(inTree) == 0 {
		// No hold evidence: S5 judges an overdue backlog by itself.
		return none, nil, "", l.emit(Outcome{Kind: Skipped, Reason: "no-terminal"}), false
	}
	type agentTerm struct {
		t      orcaterm.Terminal
		sc     *orcaterm.Screen
		family string
	}
	var agents []agentTerm
	for _, t := range inTree {
		sc, cached := d.screenOf(ctx, t, ev.cacheOK)
		ev.usedCache = ev.usedCache || cached
		fam := orcaterm.ScreenAgentFamily(sc)
		if fam == "" && t.Identity() == "" {
			continue // a shell: never a recipient
		}
		agents = append(agents, agentTerm{t, sc, fam})
	}
	switch {
	case len(agents) > 1:
		return none, nil, "", l.hold(HoldTwoAgents, ""), false
	case len(agents) == 0:
		return none, nil, "", l.hold(HoldScreenUnknown, inTree[0].Handle), false
	}
	a := agents[0]
	if !a.t.Connected || !a.t.Writable {
		return none, nil, "", l.hold(HoldScreenUnknown, a.t.Handle), false
	}
	boundAt := a.t.WorktreePath
	if dir, ok := plainDir[a.t.Handle]; ok {
		boundAt = dir
	}
	if d.Bound(boundAt) != r.WorkerID {
		return none, nil, "", l.hold(HoldBindingMismatch, a.t.Handle), false
	}
	// The interface: the screen's own family, else Orca's identity (a dialog
	// can hide the agent's chrome). Falling back is safe: without that chrome
	// the composer is never proven empty, so the screen holds, under its
	// real reason. Two disagreeing signals hold.
	family, id := a.family, a.t.Identity()
	if family == "" {
		family = id
	}
	want := r.TUI
	if want == "" {
		want = id
	}
	if family == "" || family != want || (id != "" && a.family != "" && id != a.family) {
		return none, nil, "", l.hold(HoldScreenUnknown, a.t.Handle), false
	}
	return a.t, a.sc, family, Outcome{}, true
}

// inWorktrees compares a terminal's worktree with the registered ones,
// cleaned and with symlinks resolved.
func inWorktrees(path string, trees []string) bool {
	if path == "" {
		return false
	}
	p := canonical(path)
	for _, t := range trees {
		if canonical(t) == p {
			return true
		}
	}
	return false
}

func canonical(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(r)
	}
	return filepath.Clean(p)
}

// bindingFileName is the worktree session binding `hadron team session
// start` writes into the worktree's git directory.
const bindingFileName = "hadron-team-session.json"

// BoundWorker is the worker id a worktree's session binding names, "" when
// it has none (the file does not exist), or unusableBinding when it has one
// that cannot be trusted.
func BoundWorker(worktree string) string {
	worker, _ := boundIDs(worktree)
	return worker
}

// Binding is what a worktree's session binding names (hadron-cli#2057).
type Binding struct {
	// WorkerID is "" when the worktree has no binding file.
	WorkerID string
	// SessionID is "" when there is no binding or it names no session.
	SessionID string
	// Unusable is a binding file that exists but cannot be trusted
	// (unreadable, not JSON, naming no worker): never the same as none.
	Unusable bool
}

// WorktreeBinding reads the worker and session a worktree's session binding
// names, by the same rules as BoundWorker.
func WorktreeBinding(worktree string) Binding {
	worker, session := boundIDs(worktree)
	if worker == unusableBinding {
		return Binding{Unusable: true}
	}
	return Binding{WorkerID: worker, SessionID: session}
}

func boundIDs(worktree string) (worker, session string) {
	dir, state := bindingDir(worktree)
	switch state {
	case bindingDirPlain:
		return plainBoundIDs(worktree)
	case bindingDirNone:
		return "", ""
	case bindingDirUnusable:
		return unusableBinding, ""
	}
	return readBindingIDs(filepath.Join(dir, bindingFileName))
}

// bindingDirState says what bindingDir found.
type bindingDirState int

const (
	bindingDirGit      bindingDirState = iota // dir is the worktree's git directory
	bindingDirPlain                           // a plain directory: its cache holds the binding
	bindingDirNone                            // neither: no binding location
	bindingDirUnusable                        // a .git pointer that cannot be read
)

// bindingDir is where a worktree's session binding file lives: its git
// directory, resolved through a worktree's .git pointer file.
func bindingDir(worktree string) (string, bindingDirState) {
	gitDir := filepath.Join(worktree, ".git")
	info, err := os.Stat(gitDir)
	if err != nil {
		if isPlainDir(worktree) {
			return "", bindingDirPlain
		}
		return "", bindingDirNone
	}
	if !info.IsDir() {
		b, err := os.ReadFile(gitDir)
		if err != nil {
			return "", bindingDirUnusable
		}
		pointer := trimGitdir(string(b))
		if filepath.IsAbs(pointer) {
			gitDir = pointer
		} else {
			gitDir = filepath.Join(worktree, pointer)
		}
	}
	return gitDir, bindingDirGit
}

// recordTouches reports whether rec confirmed any message in ranges.
func recordTouches(rec Record, ranges []Range) bool {
	for _, rr := range rec.Ranges {
		for _, seq := range rr.Seqs {
			if coveredBy(ranges, rr.ChannelID, rr.Incarnation, seq) {
				return true
			}
		}
	}
	return false
}

// retypeKey names one retype: the prefix record's file, for one batch of one
// worker. A different batch under the same prefix (5-7, then 5-8) is its own.
type retypeKey struct{ worker, record, batch string }

func retypeKeys(b Batch, recs []Record) []retypeKey {
	keys := make([]retypeKey, 0, len(recs))
	for _, m := range recs {
		keys = append(keys, retypeKey{b.WorkerID, recordName(m.Ranges), batchKey(b)})
	}
	return keys
}

func (d *Deliverer) alreadyRetyped(b Batch, recs []Record) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, k := range retypeKeys(b, recs) {
		if d.retyped[k] {
			return true
		}
	}
	return false
}

func (d *Deliverer) markRetyped(b Batch, recs []Record) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.retyped == nil {
		d.retyped = map[retypeKey]bool{}
	}
	for _, k := range retypeKeys(b, recs) {
		d.retyped[k] = true
	}
}

// pruneRetyped drops the worker's marks whose prefix record is no longer on
// disk (it was retired by an ack, or pruned).
func (d *Deliverer) pruneRetyped(workerID string, recs []Record) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.retyped) == 0 {
		return
	}
	live := map[string]bool{}
	for _, m := range recs {
		live[recordName(m.Ranges)] = true
	}
	for k := range d.retyped {
		if k.worker == workerID && !live[k.record] {
			delete(d.retyped, k)
		}
	}
}
