package hostrelaunch

import (
	"context"
	"testing"
)

func TestProvenResetsHaveTheirOwnBudget3482(t *testing.T) {
	f := newFixture(t)
	f.runner.ExitProof = func(context.Context, Target) (bool, error) { return true, nil }
	for n := 1; n <= 4; n++ {
		f.launched = false
		if r := f.run(t, uint64(n)); r.Status != Applied {
			t.Fatalf("reset %d: %+v", n, r)
		}
	}
	if got := len(f.store.rows[f.target.WorkerID].Attempts); got != 0 {
		t.Fatalf("resets spent %d crash attempts", got)
	}
}

func TestProvenResetStillRunsWhenCrashBudgetFull3482(t *testing.T) {
	f := newFixture(t)
	for n := 0; n < 3; n++ {
		f.launched = false
		if r := f.run(t, uint64(2*n+1)); r.Reason != Pending {
			t.Fatalf("crash %d first sweep: %+v", n, r)
		}
		if r := f.run(t, uint64(2*n+2)); r.Status != Applied {
			t.Fatalf("crash %d: %+v", n, r)
		}
	}
	f.launched = false
	f.runner.ExitProof = func(context.Context, Target) (bool, error) { return true, nil }
	if r := f.run(t, 7); r.Status != Applied {
		t.Fatalf("reset after 3 crashes: %+v", r)
	}
}
