package hostrelaunch

import (
	"context"
	"testing"
	"time"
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

func TestResetBudgetRollingHour3482(t *testing.T) {
	f := newFixture(t)
	now := f.runner.Now()
	f.runner.Now = func() time.Time { return now }
	f.runner.ExitProof = func(context.Context, Target) (bool, error) { return true, nil }
	for n := 0; n < 12; n++ {
		f.launched = false
		if r := f.run(t, uint64(n+1)); r.Status != Applied {
			t.Fatalf("reset %d: %+v", n+1, r)
		}
		now = now.Add(time.Minute)
	}
	f.launched = false
	if r := f.run(t, 13); r.Reason != ResetLimited {
		t.Fatalf("13th reset: %+v", r)
	}
	rec := f.store.rows[f.target.WorkerID]
	if len(rec.Resets) != 12 || len(rec.Attempts) != 0 || f.notices[ResetLimited] != 1 {
		t.Fatalf("record=%+v notices=%v", rec, f.notices)
	}
	now = now.Add(49 * time.Minute)
	if r := f.run(t, 14); r.Status != Applied {
		t.Fatalf("aged reset: %+v", r)
	}
}

func TestMixedCrashAndResetBudgets3482(t *testing.T) {
	f := newFixture(t)
	for n := 0; n < 2; n++ {
		f.launched = false
		if r := f.run(t, uint64(n*2+1)); r.Reason != Pending {
			t.Fatal(r)
		}
		if r := f.run(t, uint64(n*2+2)); r.Status != Applied {
			t.Fatal(r)
		}
	}
	f.runner.ExitProof = func(context.Context, Target) (bool, error) { return true, nil }
	for n := 0; n < 2; n++ {
		f.launched = false
		if r := f.run(t, uint64(5+n)); r.Status != Applied {
			t.Fatal(r)
		}
	}
	rec := f.store.rows[f.target.WorkerID]
	if len(rec.Attempts) != 2 || len(rec.Resets) != 2 {
		t.Fatalf("mixed record: %+v", rec)
	}
	f.runner.ExitProof = nil
	f.launched = false
	if r := f.run(t, 7); r.Reason != Pending {
		t.Fatal(r)
	}
	if r := f.run(t, 8); r.Status != Applied {
		t.Fatal(r)
	}
	f.launched = false
	if r := f.run(t, 9); r.Reason != RateLimited {
		t.Fatal(r)
	}
}

// A stale, mismatched or otherwise unproven exit pass is followed by the
// ordinary two-sweep path, which charges the crash budget.
func TestUnprovenExitFallsBackToCrashBudget3482(t *testing.T) {
	f := newFixture(t)
	f.runner.ExitProof = func(context.Context, Target) (bool, error) { return false, nil }
	if r := f.run(t, 1); r.Reason != NoExitProof {
		t.Fatal(r)
	}
	f.runner.ExitProof = nil
	if r := f.run(t, 1); r.Reason != Pending {
		t.Fatal(r)
	}
	if r := f.run(t, 2); r.Status != Applied {
		t.Fatal(r)
	}
	rec := f.store.rows[f.target.WorkerID]
	if len(rec.Attempts) != 1 || len(rec.Resets) != 0 {
		t.Fatalf("unproven exit: %+v", rec)
	}
}

func TestAttemptBudgetMixedHistories3526(t *testing.T) {
	f := newFixture(t)
	for n := 1; n <= 2; n++ {
		f.launched = false
		if r := f.run(t, uint64(2*n-1)); r.Reason != Pending {
			t.Fatal(r)
		}
		r := f.run(t, uint64(2*n))
		if r.Attempt != n || r.AttemptBudget != "crash" {
			t.Errorf("crash %d: %+v budget=%q", n, r, r.AttemptBudget)
		}
	}
	f.runner.ExitProof = func(context.Context, Target) (bool, error) { return true, nil }
	for n := 1; n <= 2; n++ {
		f.launched = false
		r := f.run(t, uint64(n+4))
		if r.Attempt != n || r.AttemptBudget != "proven-reset" {
			t.Errorf("reset %d: %+v budget=%q", n, r, r.AttemptBudget)
		}
	}
}

func TestAttemptBudgetBeforeClassificationAndSaveFailure3526(t *testing.T) {
	f := newFixture(t)
	first := f.run(t, 1)
	if first.Attempt != 0 || first.AttemptBudget != "" {
		t.Fatalf("pending: %+v", first)
	}
	f.store.fail = true
	f.runner.Sweep = 2
	r, err := f.runner.Execute(context.Background(), f.target)
	if err == nil || r.Attempt != 1 || r.AttemptBudget != "crash" || f.starts != 0 || len(f.store.rows[f.target.WorkerID].Attempts) != 0 {
		t.Fatalf("failed save is a candidate, not a durable charge: result=%+v err=%v", r, err)
	}
}
