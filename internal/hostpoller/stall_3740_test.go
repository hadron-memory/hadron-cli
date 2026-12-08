package hostpoller

// hadron-cli#3740: which due wakes start a verify-then-wake check, on whom,
// and that the alarm's own wake is still delivered unchanged.

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/delivery"
)

type fakeStallSource struct {
	mu        sync.Mutex
	window    time.Duration
	windowErr error
	exempt    map[string]bool
	exemptErr error
	windows   int
	standings []string
}

func (f *fakeStallSource) AlarmWindow(context.Context) (time.Duration, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.windows++
	return f.window, f.windowErr
}

func (f *fakeStallSource) StallExempt(_ context.Context, workerID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.standings = append(f.standings, workerID)
	return f.exempt[workerID], f.exemptErr
}

type stallCall struct {
	check delivery.StallCheck
	to    delivery.Recipient
}

type fakeStallVerifier struct {
	mu    sync.Mutex
	calls []stallCall
}

func (f *fakeStallVerifier) VerifyStall(_ context.Context, c delivery.StallCheck, r delivery.Recipient) (delivery.StallResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, stallCall{c, r})
	return delivery.StallResult{Verdict: delivery.StallWoken}, nil
}

func (f *fakeStallVerifier) got() []stallCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]stallCall{}, f.calls...)
}

func stallPoller(t *testing.T) (*Poller, *fakeWakes, *fakeWakeDeliverer, *fakeStallSource, *fakeStallVerifier) {
	t.Helper()
	p, _, ws, wd := wakePoller(t)
	src, v := &fakeStallSource{window: 600 * time.Second, exempt: map[string]bool{}}, &fakeStallVerifier{}
	p.EnableStallChecks(src, v)
	return p, ws, wd, src, v
}

// alarmWake is the owner's wake for an alarm about subject.
func alarmWake(owner, eventID string, chain int, alarmType, subject string) delivery.Wake {
	return delivery.Wake{Proof: "proof-" + owner, WorkerID: owner, Reasons: []delivery.WakeReason{{Kind: delivery.WakeTask,
		Task: &delivery.TaskReason{EventID: eventID, ChainIndex: chain, Event: "alarm", ID: "task-1", Title: "T", Handle: "AT1.2",
			AlarmType: alarmType, SubjectWorkerID: subject}}}}
}

func TestAStallAlarmChecksTheStalledWorkerAndStillWakesTheOwner3740(t *testing.T) {
	p, ws, wd, src, v := stallPoller(t)
	events := recordEvents(p)
	owner := alarmWake("id-iris", "ev-1", 0, "stall.no-progress", "id-iris")
	ws.page = WakePage{Wakes: []delivery.Wake{owner}}
	step(t, p)
	if got := wd.deliveries(); len(got) != 1 || got[0].wake.Proof != owner.Proof {
		t.Fatalf("the alarm's own wake must be delivered unchanged: %+v", got)
	}
	got := v.got()
	if len(got) != 1 {
		t.Fatalf("checks %+v", got)
	}
	c := got[0]
	if c.check != (delivery.StallCheck{AlarmEventID: "ev-1", Window: 600 * time.Second}) || c.to.WorkerID != "id-iris" || c.to.Name != "iris" {
		t.Fatalf("check %+v", c)
	}
	if !hasEvent(events(), "stall-verified", "a stall alarm was checked against the worker's terminal") {
		t.Fatalf("events %+v", events())
	}
	if len(src.standings) != 1 || src.standings[0] != "id-iris" {
		t.Fatalf("standing reads %v", src.standings)
	}
}

// The owner may be on another host: the check is for the subject this host
// holds, whoever the wake was for.
func TestTheCheckFollowsTheSubjectNotTheWakeRecipient3740(t *testing.T) {
	p, ws, wd, _, v := stallPoller(t)
	ws.page = WakePage{Wakes: []delivery.Wake{alarmWake("id-stranger", "ev-1", 0, "alarm.dark-worker", "id-iris")}}
	step(t, p)
	if len(wd.deliveries()) != 0 {
		t.Fatalf("delivered to a stranger: %+v", wd.deliveries())
	}
	if got := v.got(); len(got) != 1 || got[0].to.WorkerID != "id-iris" {
		t.Fatalf("checks %+v", got)
	}
}

// One alarm rides the wake of every chain position it woke: one check.
func TestOneCheckPerAlarm3740(t *testing.T) {
	p, ws, _, _, v := stallPoller(t)
	ws.page = WakePage{Wakes: []delivery.Wake{
		alarmWake("id-iris", "ev-1", 0, "stall.not-started", "id-iris"),
		alarmWake("id-stranger", "ev-1", 1, "stall.not-started", "id-iris"),
	}}
	step(t, p)
	if got := v.got(); len(got) != 1 {
		t.Fatalf("checks %+v", got)
	}
}

func TestOnlyAStallOrDarkWorkerAlarmWithASubjectStartsACheck3740(t *testing.T) {
	tick := wakeFor("id-iris")
	mention := delivery.Wake{Proof: "pm", WorkerID: "id-iris", Reasons: []delivery.WakeReason{{Kind: delivery.WakeMention}}}
	stop := delivery.Wake{Proof: "ps", WorkerID: "id-iris", Reasons: []delivery.WakeReason{{Kind: delivery.WakeStop,
		Stop: &delivery.StopReason{EventID: "s1", SignalID: "sig", Level: "PAUSE", Notice: "SET"}}}}
	assigned := alarmWake("id-iris", "ev-2", 0, "stall.no-progress", "id-iris")
	assigned.Reasons[0].Task.Event = "assigned"
	cases := map[string]delivery.Wake{
		"tick": tick, "mention": mention, "stop": stop, "an assignment": assigned,
		"another alarm":       alarmWake("id-iris", "ev-3", 0, "alarm.lead-cadence", "id-iris"),
		"no alarm type":       alarmWake("id-iris", "ev-4", 0, "", "id-iris"),
		"no subject":          alarmWake("id-iris", "ev-5", 0, "stall.no-progress", ""),
		"a subject elsewhere": alarmWake("id-iris", "ev-6", 0, "stall.no-progress", "id-stranger"),
	}
	for name, w := range cases {
		t.Run(name, func(t *testing.T) {
			p, ws, _, src, v := stallPoller(t)
			ws.page = WakePage{Wakes: []delivery.Wake{w}}
			step(t, p)
			if got := v.got(); len(got) != 0 {
				t.Fatalf("checked: %+v", got)
			}
			if len(src.standings) != 0 {
				t.Fatalf("standing read for %v", src.standings)
			}
		})
	}
}

func TestStallAlarmTypes3740(t *testing.T) {
	for typ, want := range map[string]bool{
		"stall.not-started": true, "stall.no-progress": true, "stall.owner-unreactive": true, "stall.finish-by": true,
		"alarm.dark-worker": true, "alarm.lead-cadence": false, "alarm.relaunch-stuck": false, "assignment.unassignable": false, "": false,
	} {
		if StallAlarm(typ) != want {
			t.Fatalf("StallAlarm(%q) = %v", typ, !want)
		}
	}
}

func TestAnExemptWorkerIsPassedOnAsExempt3740(t *testing.T) {
	p, ws, _, src, v := stallPoller(t)
	src.exempt["id-iris"] = true
	ws.page = WakePage{Wakes: []delivery.Wake{alarmWake("id-iris", "ev-1", 0, "stall.no-progress", "id-iris")}}
	step(t, p)
	if got := v.got(); len(got) != 1 || !got[0].check.Exempt {
		t.Fatalf("checks %+v", got)
	}
}

// Without the window or the worker's standing nothing is judged: no check,
// no verdict, and the next pass reads them again.
func TestAnUnreadableWindowOrStandingChecksNothing3740(t *testing.T) {
	for name, set := range map[string]func(*fakeStallSource){
		"window":    func(f *fakeStallSource) { f.windowErr = errors.New("down") },
		"no window": func(f *fakeStallSource) { f.window = 0 },
		"standing":  func(f *fakeStallSource) { f.exemptErr = errors.New("down") },
	} {
		t.Run(name, func(t *testing.T) {
			p, ws, wd, src, v := stallPoller(t)
			events := recordEvents(p)
			set(src)
			ws.page = WakePage{Wakes: []delivery.Wake{alarmWake("id-iris", "ev-1", 0, "stall.no-progress", "id-iris")}}
			step(t, p)
			if got := v.got(); len(got) != 0 {
				t.Fatalf("checked: %+v", got)
			}
			if len(wd.deliveries()) != 1 {
				t.Fatal("the owner's wake is delivered regardless")
			}
			found := false
			for _, e := range events() {
				found = found || e.Kind == "stall-check-failed"
			}
			if !found {
				t.Fatalf("events %+v", events())
			}
		})
	}
}

func TestStallChecksAreOffUnlessEnabled3740(t *testing.T) {
	p, _, ws, wd := wakePoller(t) // no EnableStallChecks
	ws.page = WakePage{Wakes: []delivery.Wake{alarmWake("id-iris", "ev-1", 0, "stall.no-progress", "id-iris")}}
	step(t, p)
	if len(wd.deliveries()) != 1 {
		t.Fatal("the owner's wake is delivered")
	}
}

// The skip set (hadron-cli#3740 item 2): cor:agt:080:11's never-due set,
// the PAUSED, HALTED and LEAVE_ALONE desired states, and the App's pause.
func TestTheSkipSet3740(t *testing.T) {
	live := WorkerStanding{Listed: true, Reason: "LONG_LIVED", OpenSession: true}
	if StallExemptStanding(live) {
		t.Fatal("a running long-lived worker is checked")
	}
	holds := WorkerStanding{Listed: true, Reason: "HOLDS_TASK", ShortLived: true, OpenSession: true}
	if StallExemptStanding(holds) {
		t.Fatal("a short-lived worker holding a task, with a session, is checked")
	}
	noSession := live
	noSession.OpenSession = false
	if StallExemptStanding(noSession) {
		t.Fatal("a long-lived worker stays due with no session (cor:agt:080:11)")
	}
	exempt := map[string]WorkerStanding{
		"not on this host":        {},
		"retired":                 {Listed: true, Reason: "RETIRED"},
		"paused":                  {Listed: true, Reason: "PAUSED"},
		"halted":                  {Listed: true, Reason: "HALTED"},
		"leave-alone":             {Listed: true, Reason: "LEAVE_ALONE", WouldBeReason: "LONG_LIVED", OpenSession: true},
		"team pause":              {Listed: true, Reason: "TEAM_PAUSED"},
		"resetting":               {Listed: true, Reason: "RESETTING"},
		"no open task":            {Listed: true, Reason: "NO_OPEN_TASK", ShortLived: true},
		"halted under sweep off":  {Listed: true, Reason: "SWEEP_OFF", WouldBeReason: "HALTED", OpenSession: true},
		"short-lived, no session": {Listed: true, Reason: "HOLDS_TASK", ShortLived: true},
		"dormant":                 {Listed: true, Reason: "LONG_LIVED", OpenSession: true, Dormant: true},
		"wake paused":             {Listed: true, Reason: "LONG_LIVED", OpenSession: true, WakePaused: true},
	}
	for name, s := range exempt {
		if !StallExemptStanding(s) {
			t.Fatalf("%s is in the skip set", name)
		}
	}
}
