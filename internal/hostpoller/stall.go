package hostpoller

// Verify-then-wake in the host poller (hadron-cli#3740). A due TASK wake
// whose reason is a stall or dark-worker alarm about a worker this host
// holds sends the poller to that worker's own terminal: it is woken only
// when it really looks stalled. The alarm's own wake, to the owner chain,
// is delivered unchanged (cor:agt:050:19). MENTION, TICK and STOP reasons
// never start a check.
//
// The poller types through its own delivery path with the host key
// (cor:agt:100:05); it runs no `team push` and needs no worker session.
// It posts nothing anywhere: the verdict stays on this host.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/delivery"
)

// StallSource reads, with the host key, what a stall check needs from the
// server: the App's hostAlarmWindowSeconds and whether a worker is in the
// skip set.
type StallSource interface {
	AlarmWindow(ctx context.Context) (time.Duration, error)
	StallExempt(ctx context.Context, workerID string) (bool, error)
}

// StallVerifier checks one worker for one alarm; *delivery.Deliverer is one.
type StallVerifier interface {
	VerifyStall(ctx context.Context, c delivery.StallCheck, r delivery.Recipient) (delivery.StallResult, error)
}

// EnableStallChecks turns verify-then-wake on. It runs only inside the
// wake step, so only while wakes are on.
func (p *Poller) EnableStallChecks(src StallSource, v StallVerifier) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stallSource, p.stallVerifier = src, v
}

// StallAlarm reports whether an alarm type starts a check: every stall.*
// alarm and the dark-worker alarm. Others (lead cadence, saturation, a
// stuck relaunch...) never do.
func StallAlarm(alarmType string) bool {
	return strings.HasPrefix(alarmType, "stall.") || alarmType == "alarm.dark-worker"
}

// stallTarget is one alarm to verify against one worker.
type stallTarget struct {
	alarmEventID string
	workerID     string
}

// stallTargets are the checks a page of wakes asks for, one per alarm
// event: the same alarm rides the wake of every chain position it woke.
func stallTargets(wakes []delivery.Wake) []stallTarget {
	var out []stallTarget
	seen := map[string]bool{}
	for _, w := range wakes {
		for _, r := range w.Reasons {
			t := r.Task
			// A reason without a subject resolves to no worker of this host
			// and is skipped there: it is never guessed from the task.
			if r.Kind != delivery.WakeTask || t == nil || t.Event != "alarm" || t.EventID == "" ||
				!StallAlarm(t.AlarmType) || seen[t.EventID] {
				continue
			}
			seen[t.EventID] = true
			out = append(out, stallTarget{alarmEventID: t.EventID, workerID: t.SubjectWorkerID})
		}
	}
	return out
}

// stallStep queues one check per stall alarm about a worker this host
// holds, on that worker's chain, after the step's wakes. A worker of
// another host is not this host's to check, and is skipped silently.
func (p *Poller) stallStep(ctx context.Context, wakes []delivery.Wake) {
	p.mu.Lock()
	src, v := p.stallSource, p.stallVerifier
	p.mu.Unlock()
	if src == nil || v == nil {
		return
	}
	targets := stallTargets(wakes)
	var window time.Duration
	for _, t := range targets {
		r, miss := p.resolveRecipient(t.workerID)
		if miss != missNone {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if window == 0 {
			var err error
			if window, err = src.AlarmWindow(ctx); err != nil || window <= 0 {
				// Without the window nothing is judged: no verdict, and
				// the next pass reads it again.
				p.log("stall-check-failed", "", "", "", "reading the App's alarm window failed: "+diagnostic(err))
				return
			}
		}
		t, r, window := t, r, window
		key := fmt.Sprintf("stall:%s:%s", t.workerID, t.alarmEventID)
		p.enqueue(t.workerID, key, func() { p.checkStall(ctx, src, v, t, r, window) })
	}
}

func (p *Poller) checkStall(ctx context.Context, src StallSource, v StallVerifier, t stallTarget, r delivery.Recipient, window time.Duration) {
	exempt, err := src.StallExempt(ctx, t.workerID)
	if err != nil {
		// Unknown standing: nothing typed, no verdict.
		p.log("stall-check-failed", "", "", "", "reading the worker's standing failed: "+diagnostic(err))
		return
	}
	res, err := v.VerifyStall(ctx, delivery.StallCheck{AlarmEventID: t.alarmEventID, Window: window, Exempt: exempt}, r)
	if err != nil {
		p.log("stall-check-failed", "", "", "", "verifying a stall alarm failed: "+diagnostic(err))
		return
	}
	if res.Repeat {
		return
	}
	p.log("stall-verified", "", "", string(res.Verdict), "a stall alarm was checked against the worker's terminal")
}

// WorkerStanding is what the skip set reads about one worker: its row in
// this host's desired state, plus its wake standing (cor:agt:080:11).
type WorkerStanding struct {
	// Listed: the worker has a row in this host's desired state. A worker
	// without one is not this host's to wake.
	Listed bool
	// Reason and WouldBeReason are the row's DesiredStateReason codes.
	Reason, WouldBeReason string
	// ShortLived: the worker's Agent is SHORT_LIVED.
	ShortLived bool
	// OpenSession: the row names an open session.
	OpenSession bool
	// Dormant and WakePaused are the worker's wake standing (cor:agt:080:07,
	// :03).
	Dormant, WakePaused bool
}

// exemptReasons are the desired-state reasons that put a worker in the
// skip set: cor:agt:080:11's retired worker, the PAUSED, HALTED and
// LEAVE_ALONE cases the relaunch report already treats as exempt, the App's
// team pause, a reset in progress (its host is relaunching it), and a
// short-lived worker with no open task (desired STOPPED).
var exemptReasons = map[string]bool{
	string(gen.DesiredStateReasonRetired): true, string(gen.DesiredStateReasonPaused): true,
	string(gen.DesiredStateReasonHalted): true, string(gen.DesiredStateReasonLeaveAlone): true,
	string(gen.DesiredStateReasonTeamPaused): true, string(gen.DesiredStateReasonResetting): true,
	reasonNoOpenTask: true,
}

// StallExemptStanding reports whether a worker is in the skip set. Under
// LEAVE_ALONE or SWEEP_OFF the row's reason masks the underlying one, so
// WouldBeReason is read too.
func StallExemptStanding(s WorkerStanding) bool {
	switch {
	case !s.Listed, s.Dormant, s.WakePaused:
		return true
	case exemptReasons[s.Reason], exemptReasons[s.WouldBeReason]:
		return true
	case s.ShortLived && !s.OpenSession:
		return true
	}
	return false
}

// HostID is the host id saved at the last registration, "" before one.
// Verify-then-wake's server reads name it (hadron-cli#3740).
func (p *Poller) HostID() string { return p.state.RegisteredHostID() }
