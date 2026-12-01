package hostup

import (
	"strings"
	"testing"
)

func TestOpenSessionSkipExplainsPollerOwnership3476(t *testing.T) {
	w := Worker{WorkerID: "w", Name: "W", Desired: Running, Reason: "LONG_LIVED", SessionID: "open", Setup: setup("w")}
	a := &fakeActuator{supports: map[string]bool{ActionWorkerRelaunch: true}}
	e := Engine{Source: fakeSource{snap: Snapshot{HostID: "h1", SweepMode: "APPLY", Workers: []Worker{w}}}, Observer: fakeObserver{"w": {Registered: true, WorktreeExists: true}}, Actuator: a}
	res := run(t, e, Options{Apply: true})
	if len(res.Skipped) != 1 || len(a.applied) != 0 {
		t.Fatalf("unexpected result %+v", res)
	}
	detail := res.Skipped[0].Detail
	if strings.Contains(detail, "no connected poller") || !strings.Contains(detail, "poller") || !strings.Contains(detail, "sweep") {
		t.Fatalf("misleading skip: %q", detail)
	}
}
