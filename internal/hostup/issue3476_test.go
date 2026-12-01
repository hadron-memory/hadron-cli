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

// cli#3509: the skip's reason is a stable machine code, asserted as the literal
// an agent greps for, alongside the human detail (which may be reworded).
func TestRelaunchSkipReasonCodesAreStable3509(t *testing.T) {
	for _, tc := range []struct {
		name      string
		connected bool
		code      string
		detail    string
	}{
		{"no connected poller", false, "RELAUNCH_UNPROVEN", "sweep does not relaunch"},
		{"connected poller", true, "RELAUNCH_PENDING_POLLER", "connected poller owns relaunch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := Worker{WorkerID: "w", Name: "W", Desired: Running, Reason: "LONG_LIVED", SessionID: "open", Setup: setup("w")}
			a := &fakeActuator{supports: map[string]bool{ActionWorkerRelaunch: true}}
			e := Engine{Source: fakeSource{snap: Snapshot{HostID: "h1", SweepMode: "APPLY", Workers: []Worker{w}}}, Observer: fakeObserver{"w": {Registered: true, WorktreeExists: true, PollerConnected: tc.connected}}, Actuator: a}
			res := run(t, e, Options{Apply: true})
			if len(res.Skipped) != 1 || len(a.applied) != 0 {
				t.Fatalf("unexpected result %+v", res)
			}
			got := res.Skipped[0]
			if got.Reason != tc.code || got.Action != "worker.relaunch" {
				t.Fatalf("reason %q action %q, want %s and worker.relaunch", got.Reason, got.Action, tc.code)
			}
			if !strings.Contains(got.Detail, tc.detail) {
				t.Fatalf("detail %q lacks %q", got.Detail, tc.detail)
			}
		})
	}
}
