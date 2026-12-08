package hostpoller

// Chat delivery inside the poller (cli#907, C1): after each check-in, read
// this host's due batches (S1) and hand each to the deliverer, queued on the
// same per-worker chain as host operations. The server decides recipients,
// filtering, rendering and timing; the deliverer decides only what the
// terminal shows. The poller decides only who on THIS host a batch is for.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/delivery"
)

// BatchSource reads this host's due batches with the host key.
type BatchSource interface {
	Batches(ctx context.Context) ([]delivery.Batch, error)
}

// WakeSource reads this host's due wakes with the host key (dueWakes,
// paged to exhaustion over this host's registered workers).
type WakeSource interface {
	Wakes(ctx context.Context) (WakePage, error)
}

// WakePage is one step's due wakes.
type WakePage struct {
	Wakes []delivery.Wake
	// BudgetExhausted: WAKE_BUDGET_EXHAUSTED. Nothing is typed; the
	// withheld wakes stay due.
	BudgetExhausted bool
	// Dormant and Withheld are counted in status only.
	Dormant, Withheld int
}

// WakeDeliverer carries one wake to its recipient; *delivery.Deliverer is
// one.
type WakeDeliverer interface {
	DeliverWake(ctx context.Context, w delivery.Wake, r delivery.Recipient) delivery.Outcome
}

// Deliverer carries one batch to its recipient; *delivery.Deliverer is one.
type Deliverer interface {
	Deliver(ctx context.Context, b delivery.Batch, r delivery.Recipient) delivery.Outcome
}

// ErrDeliveryScope is a host key without attention:deliver
// (APP_KEY_SCOPE_REQUIRED). One such answer is not believed (a degraded
// server has been seen to refuse a key it would accept a minute later,
// cli#2663): delivery goes off only after scopeConfirmations consecutive
// steps answer it, and an off state re-checks on a backoff and turns itself
// back on when a read succeeds. Host operations carry on throughout.
var ErrDeliveryScope = errors.New("the host key lacks attention:deliver")

// scopeOffText is the one fixed line a confirmed verdict logs.
const scopeOffText = "the host key lacks attention:deliver: delivery is off until a re-check succeeds"

const (
	// scopeConfirmations is how many consecutive delivery steps must answer
	// the scope refusal before delivery is switched off.
	scopeConfirmations = 2
	// scopeRecheckMin and scopeRecheckMax bound the off state's re-check
	// backoff: it starts at the minimum and doubles to the maximum.
	scopeRecheckMin = time.Minute
	scopeRecheckMax = 15 * time.Minute
)

// EnableDelivery turns chat delivery on.
func (p *Poller) EnableDelivery(src BatchSource, d Deliverer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.batches, p.deliverer, p.deliveryOff = src, d, false
	p.scopeStreak, p.recheckEvery, p.recheckAt = 0, 0, time.Time{}
}

// EnableWakes turns tick and task wake delivery on (cli#906 row 1). Wakes
// are read only while chat delivery is on: they share its key, scope and
// per-worker chain.
func (p *Poller) EnableWakes(src WakeSource, d WakeDeliverer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.wakes, p.wakeDeliverer = src, d
}

func (p *Poller) wakesEnabled() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.wakes != nil
}

// wakeStep reads the due wakes and queues each for its worker, after the
// step's batches on the same chain. It returns the read's step code.
func (p *Poller) wakeStep(ctx context.Context) string {
	page, err := p.wakes.Wakes(ctx)
	if errors.Is(err, ErrDeliveryScope) {
		return delivery.StepOffByScope
	}
	at := p.now().UTC()
	if err != nil {
		p.log("delivery-failed", "", "", "", "reading wakes failed: "+diagnostic(err))
		p.wakeRead(delivery.WakeRead{At: at, Read: delivery.StepReadFailed})
		return delivery.StepReadFailed
	}
	if page.BudgetExhausted {
		p.wakeRead(delivery.WakeRead{At: at, Read: delivery.WakeBudgetExhausted, Dormant: page.Dormant, Withheld: page.Withheld})
		day := at.Format(time.DateOnly)
		p.mu.Lock()
		first := p.budgetLogged != day
		p.budgetLogged = day
		p.mu.Unlock()
		if first {
			p.log("wake-budget-exhausted", "", "", "", "the App's daily wake budget is spent: no tick or task is typed until it resets")
		}
		return delivery.StepRead
	}
	p.wakeRead(delivery.WakeRead{At: at, Read: delivery.StepRead, Dormant: page.Dormant, Withheld: page.Withheld})
	for i, w := range page.Wakes {
		r, miss := p.resolveRecipient(w.WorkerID)
		if miss == missAccountTool {
			p.accountHeld(w.WorkerID)
			continue
		}
		if miss != missNone {
			p.log("delivery-skipped", "", "", "", "a wake for a worker not registered on this host ("+w.Span()+")")
			continue
		}
		if ctx.Err() != nil {
			break
		}
		// Keyed by position, not by reason keys: the queue key is never
		// logged, but keys stay out of everything but the records.
		key := fmt.Sprintf("wake:%s:%d", w.WorkerID, i)
		p.enqueue(w.WorkerID, key, func() { p.wakeDeliverer.DeliverWake(ctx, w, r) })
	}
	p.stallStep(ctx, page.Wakes)
	return delivery.StepRead
}

func (p *Poller) wakeRead(r delivery.WakeRead) {
	if p.WakeStep != nil {
		p.WakeStep(r)
	}
}

// DeliveryEnabled reports whether this run delivers.
func (p *Poller) DeliveryEnabled() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.batches != nil && !p.deliveryOff
}

// deliverStep reads the due batches and queues each for its worker, then
// does the same for the due wakes. A failure here never fails the check-in:
// operations already ran. While delivery is off it still runs, but only when
// the re-check backoff is due.
func (p *Poller) deliverStep(ctx context.Context) {
	// Episodes end on every poll, before any early return, so a worker that resolves while delivery is
	// off or not due is said again if it is held later (cli#3534, BLIND F3).
	p.endAccountEpisodes()
	if ctx.Err() != nil {
		return
	}
	if c := p.config(); c.platform && !c.Delivery.Enabled {
		// A host that runs from the platform wires delivery once; its platform row's deliveryEnabled turns
		// it off and on at the next step (hadron-cli#3237). A file's delivery is wired only when enabled.
		return
	}
	probing, ok := p.deliveryDue()
	if !ok {
		return
	}
	// The batch read is the evidence about the key's scope: wakes share the
	// key, so a wake-only refusal beside a good batch read is that read
	// failing, never a verdict (and never keeps an off state from healing).
	read := p.batchStep(ctx)
	wakeRefused := false
	if read != delivery.StepOffByScope && p.wakesEnabled() && ctx.Err() == nil {
		wakeRefused = p.wakeStep(ctx) == delivery.StepOffByScope
	}
	code := p.scopeVerdict(read, probing)
	if wakeRefused && code == delivery.StepRead {
		p.log("delivery-failed", "", "", "", "reading wakes failed: scope refused while batches read")
		code = delivery.StepReadFailed
	}
	p.stepDone(code)
}

// deliveryDue reports whether this step reads, and whether it is a re-check
// of an off state.
func (p *Poller) deliveryDue() (probing, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.batches == nil {
		return false, false
	}
	if !p.deliveryOff {
		return false, true
	}
	return true, !p.now().Before(p.recheckAt)
}

// scopeVerdict turns a step's read into the delivery state and the step code
// status records. Only consecutive scope answers switch delivery off; any
// other answer, success or failure, clears the count. An off state that
// reads successfully turns itself back on; one that is refused again, or
// cannot read, waits out its backoff.
func (p *Poller) scopeVerdict(read string, probing bool) string {
	p.mu.Lock()
	switch read {
	case delivery.StepOffByScope:
		p.scopeStreak++
		if !probing && p.scopeStreak < scopeConfirmations {
			p.mu.Unlock()
			p.log("delivery-failed", "", "", "", "the host key's scope was refused: delivery stays on until it is confirmed")
			return delivery.StepReadFailed
		}
		first := !p.deliveryOff
		p.deliveryOff = true
		p.recheckEvery = nextRecheck(p.recheckEvery, first)
		p.recheckAt = p.now().Add(p.recheckEvery)
		p.mu.Unlock()
		if first {
			p.log("delivery-off", "", "", "", scopeOffText)
		}
		return delivery.StepOffByScope
	case delivery.StepRead:
		p.scopeStreak = 0
		if probing {
			p.deliveryOff, p.recheckEvery = false, 0
			p.mu.Unlock()
			p.log("delivery-on", "", "", "", "the host key's scope is confirmed again: delivery is back on")
			return read
		}
	default: // a failed read says nothing about the scope
		p.scopeStreak = 0
		if probing {
			p.recheckAt = p.now().Add(p.recheckEvery)
			p.mu.Unlock()
			return delivery.StepOffByScope
		}
	}
	p.mu.Unlock()
	return read
}

// nextRecheck is the off state's next backoff: the minimum when it has just
// gone off, else doubled up to the maximum.
func nextRecheck(cur time.Duration, first bool) time.Duration {
	if first || cur < scopeRecheckMin {
		return scopeRecheckMin
	}
	return min(cur*2, scopeRecheckMax)
}

// diagnostic is a source's error as a log line may carry it: the code it
// declares (DeliveryCode), when that is in the known vocabulary, else
// "unclassified". Never err.Error(): a server or proxy error may echo the
// request or carry message text (Rodolfo's §10 P2 on #939), and a code is
// trusted by membership, not shape (Xan #24626).
func diagnostic(err error) string {
	var coded interface{ DeliveryCode() string }
	if errors.As(err, &coded) && delivery.KnownCode(coded.DeliveryCode()) {
		return coded.DeliveryCode()
	}
	return "unclassified"
}

func (p *Poller) batchStep(ctx context.Context) string {
	batches, err := p.batches.Batches(ctx)
	if errors.Is(err, ErrDeliveryScope) {
		return delivery.StepOffByScope
	}
	if err != nil {
		p.log("delivery-failed", "", "", "", "reading batches failed: "+diagnostic(err))
		return delivery.StepReadFailed
	}
	for _, b := range batches {
		r, miss := p.resolveRecipient(b.WorkerID)
		if miss == missAccountTool {
			p.accountHeld(b.WorkerID)
			continue
		}
		if miss != missNone {
			p.log("delivery-skipped", "", "", "", "a batch for a worker not registered on this host ("+b.Span()+")")
			continue
		}
		if ctx.Err() != nil {
			break
		}
		key := "deliver:" + b.WorkerID + ":" + b.BatchKey
		if b.BatchKey == "" {
			key = "deliver:" + b.WorkerID + ":" + b.Span()
		}
		p.enqueue(b.WorkerID, key, func() { p.deliverer.Deliver(ctx, b, r) })
	}
	return delivery.StepRead
}

// stepDone reports a finished delivery step (cli#906: `team host status`).
func (p *Poller) stepDone(read string) {
	if p.DeliveryStep != nil {
		p.DeliveryStep(p.now(), read)
	}
}

// recipientMiss says why a worker has no recipient.
type recipientMiss int

const (
	missNone         recipientMiss = iota
	missUnregistered               // not registered on this host, or not in its configuration
	missAccountTool                // its assigned account's tool is unknown and no running tool is recorded
)

// recipient is the registered worker a batch is for, from this step's
// registration answer and this host's configuration: its name, its
// interface, and its worktrees as absolute paths.
func (p *Poller) recipient(workerID string) (delivery.Recipient, bool) {
	r, miss := p.resolveRecipient(workerID)
	return r, miss == missNone
}

func (p *Poller) resolveRecipient(workerID string) (delivery.Recipient, recipientMiss) {
	p.mu.Lock()
	ref, ok := p.workerRefs[workerID]
	p.mu.Unlock()
	if !ok {
		return delivery.Recipient{}, missUnregistered
	}
	c := p.config() // one snapshot: the lookup and the recipient see the same worker
	w, ok := c.Worker(ref)
	if !ok {
		return delivery.Recipient{}, missUnregistered
	}
	tool := p.state.agentTool(workerID)
	if w.accountUnavailable && tool == "" {
		return delivery.Recipient{}, missAccountTool
	}
	recipient := c.Recipient(p.state, ref, workerID)
	if tool != "" {
		recipient.TUI = tool
	}
	return recipient, missNone
}

// accountHeldDetail is the whole delivery-account-unavailable detail: fixed, naming no account, path or text.
const accountHeldDetail = "Delivery held: the assigned account tool is unavailable; fix the local accounts file or assignment."

// accountHeld says a worker's delivery is held for its account tool, once per episode (cli#3534): the
// first held wake or batch of the episode logs delivery-account-unavailable; the rest are held silently.
// The detail is fixed: it names no account, path or message text.
func (p *Poller) accountHeld(workerID string) {
	p.mu.Lock()
	_, said := p.accountHolds[workerID]
	if !said {
		if p.accountHolds == nil {
			p.accountHolds = map[string]string{}
		}
		// The configured ref, kept so the episode outlives a registration that omits the worker for a poll.
		p.accountHolds[workerID] = p.workerRefs[workerID]
	}
	p.mu.Unlock()
	if !said && p.emit != nil {
		p.emit(Event{Time: p.now().UTC(), Kind: "delivery-account-unavailable", WorkerID: workerID,
			Detail: accountHeldDetail})
	}
}

// endAccountEpisodes ends the held episode of every worker that is no longer held for its account tool:
// it resolves again, or its assignment was removed from the configuration. Such a worker that is held again later is said again. It and
// accountHeld run only on the poll's own goroutine (deliverStep, then its batch and wake steps, in turn;
// the enqueued deliveries never call them), so a mark cannot be set between its snapshot and its delete.
func (p *Poller) endAccountEpisodes() {
	p.mu.Lock()
	held := make(map[string]string, len(p.accountHolds))
	for id, ref := range p.accountHolds {
		held[id] = ref
	}
	p.mu.Unlock()
	c := p.config()
	for id, ref := range held {
		// Judged from the configuration, never from this poll's registration: a registration that leaves a
		// still-assigned, still-unresolved worker out for a poll does not end its episode (LOCAL F1).
		w, ok := c.Worker(ref)
		if ok && w.accountUnavailable && p.state.agentTool(id) == "" {
			continue
		}
		p.mu.Lock()
		delete(p.accountHolds, id)
		p.mu.Unlock()
	}
}

// RefFor is the configured reference for a worker, matched by id, URN or
// name (names are unique per App case-insensitively, cor:agt:020:02), or ""
// when none matches. It is the poller's registration rule, for a caller that
// delivers on this host without a live registration (C2, cli#908).
func (c *Config) RefFor(id, urn, name string) string {
	for _, ref := range c.WorkerRefs() {
		if refMatches(ref, id, urn, name) {
			return ref
		}
	}
	return ""
}

// Recipient is the configured worker ref, resolved to workerID, as delivery
// needs it: its expected interface and its configured and created worktrees
// as absolute paths. The poller and C2 build it the same way.
func (c *Config) Recipient(s *State, ref, workerID string) delivery.Recipient {
	w, _ := c.Worker(ref)
	trees := []string{}
	for _, t := range s.worktreesFor(ref, w.Worktrees) {
		trees = append(trees, c.WorktreePath(t))
	}
	return delivery.Recipient{WorkerID: workerID, Name: ref, TUI: w.tui(), Worktrees: trees}
}

// Registered is every configured worker's registered directories as
// resolved absolute paths, keyed by ref (the name delivery.Recipient
// carries): how the deliverer's plain-directory claim checks see other
// workers (cli#1989).
func (c *Config) Registered(s *State) delivery.Registered {
	out := delivery.Registered{}
	for _, ref := range c.WorkerRefs() {
		w, _ := c.Worker(ref)
		dirs := []string{}
		for _, t := range s.worktreesFor(ref, w.Worktrees) {
			dirs = append(dirs, c.WorktreePath(t))
		}
		out[ref] = dirs
	}
	return out
}

// Registered is Config.Registered over this poller's configuration and
// state: the deliverer's view of every registered worker's directories.
func (p *Poller) Registered() delivery.Registered { return p.config().Registered(p.state) }
