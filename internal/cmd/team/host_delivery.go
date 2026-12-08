package team

// The host poller's S1 delivery calls (hadron-cli#907, C1, over
// hadron-server#2017): read this host's ready-to-deliver batches and
// acknowledge the ones typed, with the host's App key. S5's hold report is
// not on the server yet (#940): Hold answers delivery.ErrHoldUnavailable
// and makes no call.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/delivery"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/hostpoller"
	"github.com/hadron-memory/hadron-cli/internal/orcaterm"
)

const (
	// batchProofLife is how long a batch id is good for after the server
	// issues it (deliveryBatches: "within 15 minutes"). The expiry is taken
	// from before the read, so it is never later than the server's.
	batchProofLife = 15 * time.Minute
	// deliveryBatchesPage is the server's page ceiling (workers per page).
	deliveryBatchesPage = 200
)

type (
	genBatch      = gen.DeliveryBatchesDeliveryBatchesDeliveryBatchPageBatchesDeliveryBatch
	genBatchRange = gen.DeliveryBatchesDeliveryBatchesDeliveryBatchPageBatchesDeliveryBatchRangesDeliveryBatchRange
)

func (s *hostServer) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// deliveryCodes are the server codes a delivery error may carry into a log:
// S1's refusals (resolvers.deliveryBatch.ts and acknowledge.ts at server
// main ad7f1c2, 2026-10-19) and the generic auth refusals. Any other code is
// server-refused.
var deliveryCodes = []string{
	"APP_KEY_SCOPE_REQUIRED", "HOST_KEY_REQUIRED", "APP_NOT_FOUND", "APP_KEY_SESSION_BOUND",
	"BAD_USER_INPUT", "WAKE_PROOF_STALE", "WAKE_PROOF_INVALID", "WAKE_PROOF_REQUESTER_MISMATCH",
	"FORBIDDEN", "UNAUTHENTICATED",
}

// deliveryCallError is a delivery call's failure as the operator may see
// it: which call, and an allowlisted server code or a fixed class. It
// carries no upstream text: a server or proxy error may echo the request (a
// proof, the host key) or message text, and these errors reach the
// operator's log (Rodolfo's §10 P2 on #939).
type deliveryCallError struct{ call, code string }

func (e *deliveryCallError) Error() string        { return "delivery " + e.call + " failed: " + e.code }
func (e *deliveryCallError) DeliveryCode() string { return e.code }

// callError is the only constructor: a code outside the known vocabulary
// collapses to server-refused.
func callError(call, code string) *deliveryCallError {
	if !delivery.KnownCode(code) {
		code = "server-refused"
	}
	return &deliveryCallError{call: call, code: code}
}

// deliveryError classifies a delivery call's error. A key without the scope
// is the scope verdict (the poller confirms it before delivery goes off); anything else is that call failing.
func deliveryError(call string, err error) error {
	e := callError(call, deliveryCodeOf(err))
	if e.code == "APP_KEY_SCOPE_REQUIRED" {
		return fmt.Errorf("%w: %w", hostpoller.ErrDeliveryScope, e)
	}
	return e
}

// deliveryCodeOf reads only codes, never messages: an allowlisted server
// code, else server-refused for a GraphQL error, else the transport class.
func deliveryCodeOf(err error) string {
	for _, code := range deliveryCodes {
		if api.HasErrorCode(err, code) {
			return code
		}
	}
	if len(api.ServerMessages(err)) > 0 {
		return "server-refused"
	}
	switch exitcode.FromError(api.MapError(err)) {
	case exitcode.AuthRequired:
		return "unauthenticated"
	case exitcode.Forbidden:
		return "forbidden"
	case exitcode.Unavailable:
		return "unavailable"
	}
	return "transport-error"
}

// Batches reads every ready-to-deliver batch of the workers registered on
// this host, paged to exhaustion. The host is the key's, so no worker is
// named. A page that breaks the contract refuses the whole read: nothing
// is typed from it.
func (s *hostServer) Batches(ctx context.Context) ([]delivery.Batch, error) {
	out := []delivery.Batch{}
	var after *string
	// Every cursor seen: a repeat at any distance is a cycle (#1186, as the
	// wake read since #1183), and refuses the read rather than paging forever.
	seen := map[string]bool{}
	for {
		read := s.clock()
		resp, err := gen.DeliveryBatches(ctx, s.client, s.app, deliveryBatchesPage, after)
		if err != nil {
			return nil, deliveryError("read", err)
		}
		page := resp.DeliveryBatches
		if page == nil || page.PageInfo == nil {
			return nil, callError("read", "no-page")
		}
		for _, b := range page.Batches {
			if b == nil {
				continue
			}
			batch, err := batchFrom(b, read)
			if err != nil {
				return nil, err
			}
			out = append(out, batch)
		}
		if !page.PageInfo.HasNextPage {
			return out, nil
		}
		next := page.PageInfo.EndCursor
		if next == nil || *next == "" || seen[*next] {
			return nil, callError("read", "no-cursor")
		}
		seen[*next] = true
		after = next
	}
}

func batchFrom(b *genBatch, read time.Time) (delivery.Batch, error) {
	out := delivery.Batch{ID: b.Id, Text: b.Text, Interrupt: b.Interrupt, ProofExpiresAt: read.Add(batchProofLife), Ranges: []delivery.Range{}}
	if b.Worker != nil {
		out.WorkerID = b.Worker.Id
	}
	var err error
	if out.DeliverAfter, err = time.Parse(time.RFC3339, b.DeliverAfter); err != nil {
		return out, callError("read", "bad-deliver-after")
	}
	if out.BusyDeadline, err = time.Parse(time.RFC3339, b.BusyDeadline); err != nil {
		return out, callError("read", "bad-busy-deadline")
	}
	for _, r := range b.Ranges {
		if r == nil {
			continue
		}
		out.Ranges = append(out.Ranges, rangeFrom(r))
	}
	return out, nil
}

func rangeFrom(r *genBatchRange) delivery.Range {
	out := delivery.Range{Incarnation: r.Incarnation, FromSeq: r.FromSeq, ThroughSeq: r.ThroughSeq, Seqs: append([]int{}, r.Seqs...)}
	if r.Channel != nil {
		out.ChannelID = r.Channel.Id
	}
	return out
}

// Ack acknowledges one typed batch, or with through its covered prefix.
// Any error, a refusal included, means nothing moved.
func (s *hostServer) Ack(ctx context.Context, batchID string, through []delivery.Through) (delivery.AckResult, error) {
	var th []*gen.BatchThrough
	for _, t := range through {
		th = append(th, &gen.BatchThrough{ChannelRef: t.ChannelID, Seq: t.Seq})
	}
	resp, err := gen.AcknowledgeDeliveryBatches(ctx, s.client, []string{batchID}, th)
	if err != nil {
		return "", deliveryError("ack", err)
	}
	r := resp.AcknowledgeDeliveryBatches
	switch {
	case r == nil:
		return "", callError("ack", "no-result")
	case r.Acknowledged == 1 && r.Unchanged == 0:
		return delivery.Acked, nil
	case r.Acknowledged == 0 && r.Unchanged == 1:
		return delivery.Unchanged, nil
	}
	return "", callError("ack", "bad-count")
}

// Hold is S5's hold report, not on the server yet (#940): it answers
// ErrHoldUnavailable and makes no call.
func (s *hostServer) Hold(context.Context, string, string, string) error {
	return delivery.ErrHoldUnavailable
}

// orcaRunner is the runner delivery types through: the bounded `orca` exec.
// It is a variable only so a test can drive a whole poller step through a
// fake Orca (#1192); nothing else replaces it.
var orcaRunner = func(bin string) orcaterm.Runner { return orcaterm.Exec(bin, orcaterm.CallTimeout) }

// sharedListWindow is how long one `orca terminal list` answers every
// delivery: a cycle's worth, far under the poll interval (#2181).
var sharedListWindow = 5 * time.Second

// sharedListNow is the shared list's clock: nil is the wall clock. A test
// replaces it so a cycle is a step of the clock, not a race with it.
var sharedListNow func() time.Time

// wireDelivery turns delivery on for this run: S1's chat batches and the
// host's due tick and task wakes (hadron-cli#1178), typed through Orca on
// the same per-worker chain, with the status snapshot written after each
// step. AckMixed follows the operator's A′ (issue #2072, PR #2102) assertion in host.yaml;
// its default is off. Holds remain unreported until S5 (#940).
// It returns the deliverer it wired.
func wireDelivery(p *hostpoller.Poller, cfg *hostpoller.Config, srv *hostServer, emit func(hostpoller.Event)) *delivery.Deliverer {
	stateDir := cfg.DeliveryStateDir()
	book := delivery.NewStatusBook(stateDir)
	// One `orca terminal list` serves every delivery of a cycle (#2181).
	d := delivery.New(srv, delivery.NewSharedList(orcaterm.NewClient(orcaRunner(cfg.Delivery.OrcaBin)), sharedListWindow, sharedListNow), stateDir)
	// cli#2678: a worker held as screen-unknown for delivery.NoScreenAfter is
	// surfaced once per episode: one terminal report (locked, no_screen) the
	// roster alarm can name, and one host event naming the exact terminal. The
	// tracker only watches events; it can neither type nor touch a terminal.
	tracker := &delivery.NoScreenTracker{
		Fire: func(ep delivery.NoScreenEpisode) error {
			ctx, cancel := context.WithTimeout(context.Background(), noScreenReportTimeout)
			defer cancel()
			if err := srv.reportNoScreen(ctx, ep); err != nil {
				code := noScreenFailureCode(err)
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					code = "TIMEOUT" // the mapped error no longer says it
				}
				emit(hostpoller.Event{Time: srv.clock().UTC(), Kind: "delivery-error", Outcome: "no-screen-report", Detail: ep.Worker + ": reporting no_screen failed (" + code + "); retrying in " + delivery.NoScreenRetry.String()})
				return err
			}
			book.NoScreen(ep)
			emit(noScreenEvent(ep, srv.clock().UTC()))
			return nil
		},
		// Every later hold of a recorded episode refreshes the status line's count.
		Active: book.NoScreen,
	}
	d.Emit = func(e delivery.Event) {
		book.Observe(e)
		emit(deliveryEvent(e))
		tracker.Observe(e)
	}
	p.DeliveryStep = func(at time.Time, read string) {
		if err := book.Step(at, read); err != nil {
			emit(hostpoller.Event{Time: at.UTC(), Kind: "delivery-failed", Detail: "writing the delivery status: " + err.Error()})
		}
	}
	d.AckMixed = cfg.Delivery.AckMixed
	d.Registered = p.Registered
	d.Wakes = srv
	p.WakeStep = book.ObserveWakes
	p.EnableDelivery(srv, d)
	p.EnableWakes(srv, d)
	// Verify-then-wake (hadron-cli#3740): runs inside the wake step only.
	p.EnableStallChecks(hostStallSource{srv: srv, hostID: p.HostID}, d)
	return d
}

// Upstream machine fields an event prints: Orca's terminal handle and the
// span built from S1's channel ids. Printed only in their plain shape, else
// withheld (Rodolfo's §10 P2 on #939: no upstream free text in a log).
var (
	safeTerminal = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
	safeSpan     = regexp.MustCompile(`^[A-Za-z0-9_.:#,-]+$`)
)

func shaped(re *regexp.Regexp, s string) string {
	if len(s) <= 2048 && re.MatchString(s) {
		return s
	}
	return "withheld"
}

// deliveryEvent is one delivery outcome as a host event line: codes, ids
// and spans only, never text, draft or proof.
func deliveryEvent(e delivery.Event) hostpoller.Event {
	detail := e.Worker + " " + shaped(safeSpan, e.Span)
	if e.Terminal != "" {
		detail += " in " + shaped(safeTerminal, e.Terminal)
	}
	if e.Unreported {
		detail += ", unreported: no server hold, alarm or escalation"
	}
	if delivery.KnownCode(e.Code) {
		detail += ", server code " + e.Code
	}
	return hostpoller.Event{Time: e.Time, Kind: "delivery-" + string(e.Kind), Outcome: e.Reason, Detail: detail}
}

// noScreenReportTimeout bounds the one terminal report a no-screen episode
// sends: it runs inside the delivery event path, so a hung server must not hold
// delivery for the host.
var noScreenReportTimeout = 10 * time.Second

var (
	errNoScreenUnconfirmed = errors.New("no_screen report was not confirmed stored")
	errNoScreenRefused     = errors.New("no_screen report refused")
)

// noScreenFailureCode names why a report failed, as a code only: never the
// server's message.
func noScreenFailureCode(err error) string {
	switch {
	case errors.Is(err, errNoScreenRefused):
		return "REFUSED"
	case errors.Is(err, errNoScreenUnconfirmed):
		return "UNCONFIRMED"
	}
	return "ERROR"
}

// reportNoScreen records one no_screen episode with the server as a terminal
// report: locked, reason no_screen, as the SDL says the CLI reports it (the
// report has no field for the terminal id, held-since or pending count: those
// ride the host event line and the host status). It sends nothing to Orca.
func (s *hostServer) reportNoScreen(ctx context.Context, ep delivery.NoScreenEpisode) error {
	reason := gen.WorkerTerminalReasonNoScreen
	input := &gen.WorkerTerminalReportInput{Worker: ep.WorkerID, Status: gen.WorkerTerminalStateLocked, Prompt: gen.WorkerTerminalPromptUnknown, Reason: &reason, CheckedAt: s.clock().UTC().Format(time.RFC3339Nano)}
	resp, err := gen.HealthSweepSetTerminals(ctx, s.client, &gen.SetHostWorkerTerminalsInput{AppRef: s.app, Reports: []*gen.WorkerTerminalReportInput{input}})
	if err != nil {
		return api.MapError(err)
	}
	if resp == nil || resp.SetHostWorkerTerminals == nil {
		return errNoScreenUnconfirmed
	}
	for _, row := range resp.SetHostWorkerTerminals.Refused {
		// A stored report newer than ours already says more about this terminal
		// (the next health sweep's): ours is superseded, not failed.
		if row != nil && row.Code == "TERMINAL_REPORT_STALE" {
			continue
		}
		return errNoScreenRefused
	}
	return nil
}

// noScreenEvent is the one host event line an episode records: codes, ids and
// counts only, so a person can open the exact terminal in Orca.
func noScreenEvent(ep delivery.NoScreenEpisode, at time.Time) hostpoller.Event {
	detail := ep.Worker + ": no screen since " + ep.HeldSince.UTC().Format(time.RFC3339) + ", " + strconv.Itoa(ep.Pending) + " pending"
	if ep.Terminal != "" {
		detail += ", terminal " + shaped(safeTerminal, ep.Terminal)
	}
	return hostpoller.Event{Time: at, Kind: "delivery-no-screen", Outcome: delivery.HoldScreenUnknown, Detail: detail}
}
