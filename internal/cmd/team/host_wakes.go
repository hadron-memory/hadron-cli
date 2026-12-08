package team

// The host poller's tick and task wake calls (hadron-cli#1178, the dueWakes
// half of cli#906 row 1): read this host's due wakes and hand back the
// proofs of the ones typed, with the host's App key. hadron-cli#1629: it
// accepts STOP and types stop notices (hadron-server#2169, cor:agt:090:04),
// and its whole-lane read declares the host's lane.

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/api/gen"
	"github.com/hadron-memory/hadron-cli/internal/delivery"
	"github.com/hadron-memory/hadron-cli/internal/hostpoller"
)

// dueWakesPage is the server's page ceiling (workers per page). A lane that
// fits one page is read whole in one call, which is what declares it as
// served for stop notices (cor:agt:090:04); a larger lane is still read, but
// does not declare, and a stop set over it stays refused.
const dueWakesPage = 200

// wakeAccepts is every reason kind this deliverer types (hadron-cli#1629).
// Listing STOP is a promise to type the notices (cor:agt:090:04): the server
// then accepts stop signals over this host's workers.
var wakeAccepts = []gen.WakeKind{gen.WakeKindMention, gen.WakeKindTick, gen.WakeKindTask, gen.WakeKindStop}

type (
	genWakePage   = gen.DueWakesDueWakesDueWakePage
	genWake       = gen.DueWakesDueWakesDueWakePageWakesDueWake
	genWakeReason = gen.DueWakesDueWakesDueWakePageWakesDueWakeReasonsWakeReason
)

// Wakes reads every due wake of the workers registered on this host, paged
// to exhaustion. A page that breaks the contract refuses the whole read:
// nothing is typed from it. A spent budget returns no wakes at all.
func (s *hostServer) Wakes(ctx context.Context) (hostpoller.WakePage, error) {
	out := hostpoller.WakePage{Wakes: []delivery.Wake{}}
	var after *string
	// Every cursor seen: a repeat at any distance is a cycle (Joost's BLIND
	// P2 on #1183), and refuses the read rather than paging forever.
	seen := map[string]bool{}
	for {
		page, err := s.dueWakes(ctx, after)
		if err != nil {
			return hostpoller.WakePage{}, deliveryError("wake-read", err)
		}
		if page == nil || page.PageInfo == nil {
			return hostpoller.WakePage{}, callError("wake-read", "no-page")
		}
		out.Dormant += len(page.Dormant)
		// withheld is the App's count, not this page's: keep the largest.
		out.Withheld = max(out.Withheld, page.Withheld)
		if page.Status == gen.DueWakeStatusWakeBudgetExhausted {
			out.BudgetExhausted, out.Wakes = true, []delivery.Wake{}
			return out, nil
		}
		for _, w := range page.Wakes {
			if w == nil {
				continue
			}
			wake, err := wakeFrom(w)
			if err != nil {
				return hostpoller.WakePage{}, err
			}
			out.Wakes = append(out.Wakes, wake)
		}
		if !page.PageInfo.HasNextPage {
			return out, nil
		}
		next := page.PageInfo.EndCursor
		if next == nil || *next == "" || seen[*next] {
			return hostpoller.WakePage{}, callError("wake-read", "no-cursor")
		}
		seen[*next] = true
		after = next
	}
}

// dueWakes reads one page. It asks for DueTaskReason.alarm
// (hadron-server#6262, hadron-cli#3740) and falls back to DueWakesNoAlarm
// when the server rejects only that field as schema skew, so an older server
// keeps every wake; verify-then-wake then sees no alarm and checks nothing.
// The fallback is remembered and the full read retried every
// refusedReprobeEvery, so a server upgraded while the host runs is noticed.
// Any other failure is the read's own error: it never falls back.
func (s *hostServer) dueWakes(ctx context.Context, after *string) (*genWakePage, error) {
	now := s.clock()
	if at := s.noAlarmAt.Load(); at == 0 || now.Sub(time.Unix(0, at)) >= refusedReprobeEvery {
		resp, err := gen.DueWakes(ctx, s.client, s.app, dueWakesPage, wakeAccepts, after)
		if err == nil {
			s.noAlarmAt.Store(0)
			return resp.DueWakes, nil
		}
		if !api.IsGraphQLValidationOnlyFor(err, "alarm") {
			return nil, err
		}
		s.noAlarmAt.Store(now.UnixNano())
	}
	resp, err := gen.DueWakesNoAlarm(ctx, s.client, s.app, dueWakesPage, wakeAccepts, after)
	if err != nil {
		return nil, err
	}
	return pageWithoutAlarm(resp.DueWakes)
}

// pageWithoutAlarm carries a DueWakesNoAlarm page into DueWakes's types.
// The two selections differ only by `alarm`, so the JSON shape converts
// field for field and every alarm stays nil.
func pageWithoutAlarm(p *gen.DueWakesNoAlarmDueWakesDueWakePage) (*genWakePage, error) {
	if p == nil {
		return nil, nil
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	var out genWakePage
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func wakeFrom(w *genWake) (delivery.Wake, error) {
	out := delivery.Wake{Proof: w.Proof, NamesChannels: len(w.Channels) > 0, Reasons: []delivery.WakeReason{}}
	if w.Worker != nil {
		out.WorkerID = w.Worker.Id
	}
	// The server's line for the wake's ticks, as given: no trim, repair or
	// cut (cor:agt:080:26). A null or omitted value is "" and the renderer
	// composes its own line.
	if w.TickText != nil {
		out.TickText = *w.TickText
	}
	var err error
	if out.DeliverAfter, err = time.Parse(time.RFC3339, w.DeliverAfter); err != nil {
		return out, callError("wake-read", "bad-deliver-after")
	}
	if out.BusyDeadline, err = time.Parse(time.RFC3339, w.BusyDeadline); err != nil {
		return out, callError("wake-read", "bad-busy-deadline")
	}
	for _, r := range w.Reasons {
		if r != nil {
			out.Reasons = append(out.Reasons, reasonFrom(r))
		}
	}
	return out, nil
}

// reasonFrom maps one reason as given. A reason missing what its kind needs
// (a tick without its ticker or tick time) maps incomplete, and the
// deliverer refuses that wake as malformed: logged, never typed, left due.
func reasonFrom(r *genWakeReason) delivery.WakeReason {
	out := delivery.WakeReason{Kind: delivery.WakeKind(r.Kind)}
	if t := r.Ticker; t != nil {
		out.TickerID, out.TickerName = t.Id, t.Name
		if t.LastTickAt != nil {
			if at, err := time.Parse(time.RFC3339, *t.LastTickAt); err == nil {
				out.LastTickAt = at
			}
		}
	}
	if t := r.Task; t != nil {
		out.Task = &delivery.TaskReason{EventID: t.EventId, ChainIndex: t.ChainIndex, Event: wakeEventWords(string(t.Event)), ID: t.Id, Title: t.Title, Handle: t.Handle}
		if t.QuestionCode != nil {
			out.Task.QuestionCode = *t.QuestionCode
		}
		// hadron-server#6262: the alarm's type and the worker it concerns,
		// as given. A null subject leaves the id empty: verify-then-wake
		// then checks no one, and never guesses from the task's assignee.
		if a := t.Alarm; a != nil {
			out.Task.AlarmType = a.Type
			if a.SubjectWorker != nil {
				out.Task.SubjectWorkerID = a.SubjectWorker.Id
			}
		}
	}
	// WakeReason.action as the server answered (cor:agt:080:23): code, state,
	// loc and URN verbatim, never resolved or rendered here. WITHHELD stays
	// WITHHELD, distinct from UNMAPPED.
	// DueStopReason as given (hadron-cli#1629). interrupt is carried and
	// never acted on: no notice sends an interrupt key (option A).
	if st := r.Stop; st != nil {
		out.Stop = &delivery.StopReason{EventID: st.EventId, SignalID: st.SignalId, Level: string(st.Level), Notice: string(st.Notice), Interrupt: st.Interrupt}
	}
	if a := r.Action; a != nil {
		out.Action = &delivery.TickAction{Code: a.Code, State: string(a.State)}
		if a.TaskLoc != nil {
			out.Action.TaskLoc = *a.TaskLoc
		}
		if a.TaskUrn != nil {
			out.Action.TaskURN = *a.TaskUrn
		}
	}
	return out
}

// wakeEventWords is a TaskWakeEvent as the typed line words it: ASSIGNED is
// "assigned", CHILD_FINISHED "child finished"; ANSWERED is "answered", which
// the delivery line then words as a sentence naming the question code
// (cli#2762). A value this build does not know is kept verbatim rather than
// guessed or refused.
func wakeEventWords(ev string) string {
	switch ev {
	case "ASSIGNED", "CHILD_FINISHED", "CHILD_CANCELLED", "ALARM", "END_SESSION", "MATCHED", "REASSIGNED", "ANSWERED":
		return strings.ToLower(strings.ReplaceAll(ev, "_", " "))
	default:
		return ev
	}
}

// AckWake hands back one typed wake's proof. Any error, a refusal included,
// means nothing moved.
func (s *hostServer) AckWake(ctx context.Context, proof string) (delivery.AckResult, error) {
	resp, err := gen.AcknowledgeWakes(ctx, s.client, []string{proof})
	if err != nil {
		return "", deliveryError("wake-ack", err)
	}
	r := resp.AcknowledgeWakes
	switch {
	case r == nil:
		return "", callError("wake-ack", "no-result")
	case r.Acknowledged == 1 && r.Unchanged == 0:
		return delivery.Acked, nil
	case r.Acknowledged == 0 && r.Unchanged == 1:
		return delivery.Unchanged, nil
	}
	return "", callError("wake-ack", "bad-count")
}
