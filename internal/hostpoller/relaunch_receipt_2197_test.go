package hostpoller

import (
	"github.com/hadron-memory/hadron-cli/internal/hostrelaunch"
	"reflect"
	"testing"
)

func TestLogRelaunchPropagatesForeignCount2197(t *testing.T) {
	p, _, _ := testPoller(t)
	var events []Event
	p.emit = func(e Event) { events = append(events, e) }
	p.logRelaunch(hostrelaunch.Target{WorkerID: "worker", SessionID: "session"}, hostrelaunch.Result{ForeignUIDSkipped: 13, Status: "skipped", Reason: "RELAUNCH_AGENT_PRESENT"})
	if len(events) != 1 {
		t.Fatalf("events=%d", len(events))
	}
	if events[0].ForeignUIDSkipped != 13 {
		t.Fatalf("count lost from receipt: %+v", events[0])
	}
	if events[0].Kind != "relaunch" || events[0].WorkerID != "worker" {
		t.Fatalf("wrong receipt: %+v", events[0])
	}
}

func TestRelaunchAttemptBudgetPropagates3526(t *testing.T) {
	for _, budget := range []string{"crash", "proven-reset"} {
		t.Run(budget, func(t *testing.T) {
			p, _, _ := testPoller(t)
			var events []Event
			p.emit = func(e Event) { events = append(events, e) }
			r := hostrelaunch.Result{Attempt: 2}
			field := reflect.ValueOf(&r).Elem().FieldByName("AttemptBudget")
			if field.IsValid() && field.CanSet() {
				field.SetString(budget)
			}
			p.logRelaunch(hostrelaunch.Target{WorkerID: "worker"}, r)
			if len(events) != 1 {
				t.Fatalf("events=%v", events)
			}
			got := reflect.ValueOf(events[0]).FieldByName("AttemptBudget")
			if !got.IsValid() || got.String() != budget {
				t.Fatalf("event lost %q: %+v", budget, events[0])
			}
		})
	}
}
