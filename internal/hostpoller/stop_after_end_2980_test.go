//go:build linux

package hostpoller

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/delivery"
)

// hadron-cli#2980: when a `stop_on_end: always` worker's session ends by the
// agent's own call, the host stops that worker's agent process without a
// worker.end (cor:agt:050:10; Holger's ruling A of 2026-11-30 extends it to an
// opt-in long-lived worker). The stop rests on the four-part proof: the process
// is the one this host launched in the worker's worktree for the session that
// ended (cwd), a fresh read finds no task assigned to the worker still pending
// or started (task finished), a fresh desired-state read shows no open session
// (session ended), and the worktree is a clean Git tree (tree clean). A worker
// the desired state skips (leave-alone, paused, halted, resetting, retired,
// team-paused, sweep off) is never stopped. The stop is recorded in the host's
// own log only: no platform record of a new kind (cor:agt:070:03).

type stopAfterEnd2980 struct {
	*loopFixture2060
	src   *agentlessSource
	ended *fakeAgent

	mu        sync.Mutex
	openTask  bool
	taskErr   error
	taskAsked []string
	tree      GitTreeState
	treeErr   error
	treeAsked []string
	events    []Event
	reports   []SweepReport
}

func longRow2980(session string) RelaunchWorker {
	return RelaunchWorker{WorkerID: "id-iris", Family: "claude", Desired: "RUNNING", Reason: "LONG_LIVED", SessionID: session, Worktrees: []string{"repo/iris"}}
}

// newStopAfterEnd2980 is a host whose launched agent served session s1 in
// repo/iris, and whose desired state now shows row (the first read and every
// fresh read alike, unless a test swaps src.nth).
func newStopAfterEnd2980(t *testing.T, row RelaunchWorker, stopOnEnd string) *stopAfterEnd2980 {
	t.Helper()
	f := &stopAfterEnd2980{loopFixture2060: newLoopFixture2060(t), tree: GitTreeState{InGit: true, Upstream: "origin/iris/work"}}
	withStop(f.p, stopOnEnd)
	snap := f.source.snapshot
	snap.Workers = []RelaunchWorker{row}
	f.src = &agentlessSource{nth: func(int) RelaunchSnapshot { return snap }}
	d := f.p.relaunch
	d.Source = f.src
	d.OpenTasks = func(_ context.Context, app, worker string) (bool, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.taskAsked = append(f.taskAsked, app+"/"+worker)
		return f.openTask, f.taskErr
	}
	d.TreeState = func(_ context.Context, dir string) (GitTreeState, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.treeAsked = append(f.treeAsked, dir)
		return f.tree, f.treeErr
	}
	d.ReportSweep = func(_ context.Context, r SweepReport) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.reports = append(f.reports, r)
		return nil
	}
	f.p.emit = func(e Event) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.events = append(f.events, e)
	}
	f.ended = &fakeAgent{done: make(chan struct{}), pid: 4242}
	f.p.trackAgent("id-iris", "repo/iris", f.ended)
	f.p.mu.Lock()
	f.p.agentSessions["id-iris"] = "s1"
	f.p.mu.Unlock()
	// The agent's own `session end` cleared the worktree binding.
	f.p.bound = func(string) delivery.Binding { return delivery.Binding{} }
	return f
}

func (f *stopAfterEnd2980) sweep(t *testing.T) {
	t.Helper()
	if err := f.p.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.p.Wait()
}

func (f *stopAfterEnd2980) logged(kind string) []Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Event
	for _, e := range f.events {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// skippedFor asserts the not-stopped reason the host logged names the guard
// that decided, so a guard backstopped by a later one is still pinned.
func (f *stopAfterEnd2980) skippedFor(t *testing.T, code, detail string) {
	t.Helper()
	for _, e := range f.logged("session-ended-stop-skipped") {
		if e.Reason == code && strings.Contains(e.Detail, detail) {
			return
		}
	}
	t.Errorf("no skip event has reason %q and detail %q: %+v", code, detail, f.logged("session-ended-stop-skipped"))
}

func (f *stopAfterEnd2980) notStopped(t *testing.T, why string) {
	t.Helper()
	if n := f.ended.terminations(); n != 0 {
		t.Fatalf("%s: the agent was stopped (%d terminations)", why, n)
	}
	if len(f.logged("session-ended-stop")) != 0 {
		t.Fatalf("%s: a stop was logged: %+v", why, f.logged("session-ended-stop"))
	}
}

// Acceptance 1 (red on main: the process stays alive): a long-lived always
// worker whose session the agent ended is stopped by the host, with no
// worker.end, and the stop is in the host's own log with its reason.
func TestStopAfterAgentEndedSessionStopsTheAgent2980(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	f.sweep(t)
	if n := f.ended.terminations(); n != 1 {
		t.Fatalf("terminations = %d, want 1: the host must stop the agent of an always worker whose session ended", n)
	}
	got := f.logged("session-ended-stop")
	if len(got) != 1 {
		t.Fatalf("the stop must be recorded once in the host's log, got %+v", f.events)
	}
	for _, want := range []string{"s1", "no task", "clean"} {
		if !strings.Contains(got[0].Detail, want) {
			t.Errorf("the log line must give the reason (%q missing): %q", want, got[0].Detail)
		}
	}
	if got[0].WorkerID != "id-iris" || got[0].SessionID != "s1" {
		t.Errorf("the log line must name the worker and the ended session: %+v", got[0])
	}
	if len(f.taskAsked) != 1 || f.taskAsked[0] != "app-id/id-iris" {
		t.Errorf("task finished must be a fresh read for this worker in this App: %v", f.taskAsked)
	}
	if len(f.treeAsked) != 1 || f.treeAsked[0] != f.p.config().WorktreePath("repo/iris") {
		t.Errorf("tree clean must be read in the agent's own worktree: %v", f.treeAsked)
	}
	if f.src.workerReads == 0 {
		t.Error("session ended must be confirmed by a fresh read about this worker")
	}
	if len(f.launches) != 0 {
		t.Error("the stop never launches")
	}
}

// cor:agt:050:10 itself: a short-lived always worker (desired STOPPED, no open
// task) whose session the agent ended is stopped the same way.
func TestStopAfterAgentEndedSessionShortLived2980(t *testing.T) {
	f := newStopAfterEnd2980(t, RelaunchWorker{WorkerID: "id-iris", Family: "claude", Desired: "STOPPED", Reason: "NO_OPEN_TASK", Worktrees: []string{"repo/iris"}}, StopOnEndAlways)
	f.sweep(t)
	if n := f.ended.terminations(); n != 1 {
		t.Fatalf("terminations = %d, want 1", n)
	}
}

// Acceptance 2: stop_on_end unset, never or manager stops nothing.
func TestStopAfterAgentEndedSessionOnlyForAlways2980(t *testing.T) {
	for _, mode := range []string{"", StopOnEndNever, StopOnEndManager} {
		f := newStopAfterEnd2980(t, longRow2980(""), mode)
		f.sweep(t)
		f.notStopped(t, "stop_on_end "+mode)
	}
}

// Acceptance 4, the pin: a second task still open (pending, or started and
// waiting on children) means no stop; so does a task read that fails.
func TestStopAfterAgentEndedSessionNotWhileATaskIsOpen2980(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	f.openTask = true
	f.sweep(t)
	f.notStopped(t, "a task assigned to the worker is still open")
	if len(f.taskAsked) == 0 {
		t.Fatal("the task state must be read before deciding")
	}

	g := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	g.taskErr = errors.New("server unreachable")
	g.sweep(t)
	g.notStopped(t, "the task read failed (unknown is not zero)")
}

// Acceptance 3: the cwd proof. An agent whose recorded worktree is not the
// worker's desired one, a binding naming another worker or another session,
// or an unreadable binding is not stopped.
func TestStopAfterAgentEndedSessionNeedsTheCwdProof2980(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	if err := os.MkdirAll(f.p.config().WorktreePath("repo/other"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.p.mu.Lock()
	f.p.agentTrees["id-iris"] = "repo/other"
	f.p.mu.Unlock()
	f.sweep(t)
	f.notStopped(t, "the launched agent runs in another worktree than the worker's")
	f.skippedFor(t, "WORKTREE_MISMATCH", "is not the worker's worktree repo/iris")

	missing := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	missing.p.mu.Lock()
	delete(missing.p.agentTrees, "id-iris")
	missing.p.mu.Unlock()
	missing.sweep(t)
	missing.notStopped(t, "the launched agent's worktree is not recorded")
	missing.skippedFor(t, "WORKTREE_MISMATCH", "worktree for repo/iris is not recorded")

	for _, tc := range []struct {
		name    string
		binding delivery.Binding
		detail  string
	}{
		{"another worker", delivery.Binding{WorkerID: "id-someone", SessionID: "x"}, "bound to another worker"},
		{"another session", delivery.Binding{WorkerID: "id-iris", SessionID: "s2"}, "bound to another session"},
		{"unreadable", delivery.Binding{Unusable: true}, "binding that cannot be read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
			g.p.bound = func(string) delivery.Binding { return tc.binding }
			g.sweep(t)
			g.notStopped(t, "binding of "+tc.name)
			g.skippedFor(t, "STOP_NOT_CONFIRMED", tc.detail)
		})
	}
}

// The session-ended proof: the agent's session must be one this host recorded,
// and a fresh read must still show no open session for the worker.
func TestStopAfterAgentEndedSessionNeedsTheSessionProof2980(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	f.p.mu.Lock()
	delete(f.p.agentSessions, "id-iris")
	f.p.mu.Unlock()
	f.sweep(t)
	f.notStopped(t, "the session the agent serves is not recorded (a launch that has not bound yet)")
	f.skippedFor(t, "SESSION_NOT_RECORDED", "is not recorded")

	g := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	first := g.src.nth
	g.src.nth = func(read int) RelaunchSnapshot {
		s := first(read)
		if read > 1 {
			s.Workers = []RelaunchWorker{longRow2980("s1")}
		}
		return s
	}
	g.sweep(t)
	g.notStopped(t, "the fresh read shows the session open")

	h := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	h.src.failAt = 2
	h.sweep(t)
	h.notStopped(t, "the fresh read failed")
	h.skippedFor(t, "FRESH_READ_FAILED", "could not be re-read")

	// A fresh read that no longer shows the worker on this host, or shows it
	// with another worktree, voids the proof.
	for name, rows := range map[string][]RelaunchWorker{
		"no row":         {},
		"other worktree": {{WorkerID: "id-iris", Family: "claude", Desired: "RUNNING", Reason: "LONG_LIVED", Worktrees: []string{"repo/other"}}},
	} {
		k := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
		base := k.src.nth
		k.src.nth = func(read int) RelaunchSnapshot {
			s := base(read)
			if read > 1 {
				s.Workers = rows
			}
			return s
		}
		k.sweep(t)
		k.notStopped(t, "fresh read: "+name)
		k.skippedFor(t, "FRESH_ROW_CHANGED", "no longer shows the worker")
	}
}

// A standing reason not to stop is logged once, not on every pass.
func TestStopAfterAgentEndedSessionLogsAStandingSkipOnce2980(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	f.openTask = true
	f.sweep(t)
	f.sweep(t)
	f.sweep(t)
	if n := len(f.logged("session-ended-stop-skipped")); n != 1 {
		t.Fatalf("the same skip was logged %d times over three passes, want 1", n)
	}
	f.notStopped(t, "a task is open")
}

// The tree-clean proof: a dirty tree, a directory that is not a Git tree, and
// a Git read that fails are not stopped.
func TestStopAfterAgentEndedSessionNeedsACleanTree2980(t *testing.T) {
	for name, set := range map[string]func(*stopAfterEnd2980){
		"dirty":    func(f *stopAfterEnd2980) { f.tree = GitTreeState{InGit: true, Dirty: true} },
		"not git":  func(f *stopAfterEnd2980) { f.tree = GitTreeState{} },
		"git fail": func(f *stopAfterEnd2980) { f.treeErr = errors.New("git exploded") },
	} {
		f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
		set(f)
		f.sweep(t)
		f.notStopped(t, name)
	}
}

// As built for cor:agt:050:10: a worker marked leave-alone, paused, halted,
// resetting or retired (and team-paused, sweep off, or a short-lived one
// holding a task) is skipped.
func TestStopAfterAgentEndedSessionSkipsWorkersTheDesiredStateHolds2980(t *testing.T) {
	for _, row := range []RelaunchWorker{
		{Desired: "", Reason: "LEAVE_ALONE"},
		{Desired: "STOPPED", Reason: "PAUSED"},
		{Desired: "STOPPED", Reason: "TEAM_PAUSED"},
		{Desired: "STOPPED", Reason: "HALTED"},
		{Desired: "STOPPED", Reason: "RESETTING"},
		{Desired: "STOPPED", Reason: "RETIRED"},
		{Desired: "", Reason: "SWEEP_OFF"},
		{Desired: "RUNNING", Reason: "HOLDS_TASK"},
	} {
		row.WorkerID, row.Family, row.Worktrees = "id-iris", "claude", []string{"repo/iris"}
		f := newStopAfterEnd2980(t, row, StopOnEndAlways)
		f.sweep(t)
		f.notStopped(t, "desired reason "+row.Reason)
	}
	// The fresh read decides too: a worker paused between the two reads is skipped.
	g := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	first := g.src.nth
	g.src.nth = func(read int) RelaunchSnapshot {
		s := first(read)
		if read > 1 {
			s.Workers = []RelaunchWorker{{WorkerID: "id-iris", Family: "claude", Desired: "STOPPED", Reason: "PAUSED", Worktrees: []string{"repo/iris"}}}
		}
		return s
	}
	g.sweep(t)
	g.notStopped(t, "paused between the two reads")
}

// FIT condition 2: the stop is the host's own record. The sweep's run record
// (a platform write) carries nothing new for it: the row stays the
// NO_OPEN_SESSION skip it was, and no line is APPLIED.
func TestStopAfterAgentEndedSessionWritesNoNewPlatformRecord2980(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	f.sweep(t)
	if f.ended.terminations() != 1 {
		t.Fatal("precondition: the agent was stopped")
	}
	for _, r := range f.reports {
		for _, l := range r.Lines {
			if l.Outcome != "SKIPPED" || l.Reason != "NO_OPEN_SESSION" {
				t.Errorf("the sweep record gained a line for the stop: %+v", l)
			}
		}
	}
}

// A stopped agent is forgotten, so the next pass does not stop or log again.
func TestStopAfterAgentEndedSessionStopsOnce2980(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	f.sweep(t)
	f.sweep(t)
	if n := f.ended.terminations(); n != 1 {
		t.Fatalf("terminations = %d after two passes, want 1", n)
	}
	if n := len(f.logged("session-ended-stop")); n != 1 {
		t.Fatalf("stop logged %d times, want 1", n)
	}
}

// cli#3445 QA: the first read's reason check stands on its own. A first read
// that holds the worker (PAUSED) is skipped even when the fresh read would
// let the stop run, so the fresh check is not its only guard.
func TestStopAfterAgentEndedSessionFirstReadReasonDecides2980(t *testing.T) {
	f := newStopAfterEnd2980(t, RelaunchWorker{WorkerID: "id-iris", Family: "claude", Desired: "STOPPED", Reason: "PAUSED", Worktrees: []string{"repo/iris"}}, StopOnEndAlways)
	first := f.src.nth
	f.src.nth = func(read int) RelaunchSnapshot {
		s := first(read)
		if read > 1 {
			s.Workers = []RelaunchWorker{longRow2980("")}
		}
		return s
	}
	f.sweep(t)
	f.notStopped(t, "the first read holds the worker")
	f.skippedFor(t, "DESIRED_HOLDS", "desired state is STOPPED (PAUSED)")
}

// cli#3445 BLIND F2: the stop acts on the configuration as it reads at the
// fresh read. An entry reloaded to stop_on_end: never between the reads stops
// nothing.
func TestStopAfterAgentEndedSessionHonoursAConfigChangeBetweenReads2980(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	first := f.src.nth
	f.src.nth = func(read int) RelaunchSnapshot {
		if read > 1 {
			withStop(f.p, StopOnEndNever)
		}
		return first(read)
	}
	f.sweep(t)
	f.notStopped(t, "stop_on_end changed to never between the reads")
	f.skippedFor(t, "FRESH_NOT_ALWAYS", "is now never")
}

// cli#3445 BLIND F5: the once-only log keys on the reason's code, not its
// text, so a reason that embeds a changing error still logs once.
func TestStopAfterAgentEndedSessionDedupesOnTheCodeNotTheText2980(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	n := 0
	f.p.relaunch.OpenTasks = func(context.Context, string, string) (bool, error) {
		n++
		return false, errors.New("timeout after " + strings.Repeat("x", n))
	}
	f.sweep(t)
	f.sweep(t)
	f.sweep(t)
	got := f.logged("session-ended-stop-skipped")
	if n != 3 || len(got) != 1 {
		t.Fatalf("reads=%d logged=%d, want 3 reads and one log line for one standing reason", n, len(got))
	}
	if got[0].Reason != "TASKS_UNREADABLE" {
		t.Errorf("the skip event must carry its stable code: %+v", got[0])
	}
	f.notStopped(t, "the task read keeps failing")
}

// A row naming an open session must not enter the stop proof even if this
// helper is called directly. The relaunch loop also guards the call.
func TestStopAfterEndDoesNotInspectAnOpenSession3453(t *testing.T) {
	row := longRow2980("still-open")
	f := newStopAfterEnd2980(t, row, StopOnEndAlways)
	// nth is the fixture's pure snapshot function; only RelaunchWorker increments
	// workerReads. No sweep or dispatch runs concurrently with this direct call.
	initial := f.src.nth(0)
	f.p.mu.Lock()
	f.p.workerRefs[row.WorkerID] = "iris"
	f.p.mu.Unlock()
	if _, _, _, _, ok := f.p.relaunchTarget(initial, row); !ok {
		t.Fatal("precondition: the row must otherwise resolve to a valid stop target")
	}
	f.p.sweepStopAfterEnd(context.Background(), f.p.relaunch, initial, row)
	f.notStopped(t, "the row names an open session")
	if f.src.workerReads != 0 || len(f.taskAsked) != 0 || len(f.treeAsked) != 0 || len(f.logged("session-ended-stop-skipped")) != 0 {
		t.Fatalf("open session must not enter the stop proof: fresh=%d tasks=%v trees=%v events=%v", f.src.workerReads, f.taskAsked, f.treeAsked, f.events)
	}
}

// The sweep's call-site guard and the helper's own guard together must leave
// a row with an open session out of the session-ended stop path.
func TestStopAfterEndSweepLeavesAnOpenSessionOut3453(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980("still-open"), StopOnEndAlways)
	f.sweep(t)
	f.notStopped(t, "the worker still has an open session")
	if got := f.logged("session-ended-stop-skipped"); len(got) != 0 {
		t.Fatalf("open session entered the stop path: %+v", got)
	}
}

// Observe the actual sweep call, independently of the helper's own guard.
// A no-session row is a positive control for the observation seam.
func TestStopAfterEndCallSiteGuard3472(t *testing.T) {
	for _, tc := range []struct {
		session string
		want    int32
	}{{"open", 0}, {"", 1}} {
		f := newStopAfterEnd2980(t, longRow2980(tc.session), StopOnEndAlways)
		var calls atomic.Int32
		f.p.relaunch.stopAfterEnd = func(context.Context, *RelaunchDependencies, RelaunchSnapshot, RelaunchWorker) { calls.Add(1) }
		f.sweep(t)
		if got := calls.Load(); got != tc.want {
			t.Errorf("session %q: calls=%d, want %d", tc.session, got, tc.want)
		}
	}
}

// A valid empty-session row reaches the stop path in the same fixture.
func TestStopAfterEndValidTargetControl3472(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	f.p.mu.Lock()
	f.p.workerRefs["id-iris"] = "iris"
	f.p.mu.Unlock()
	if _, _, _, _, ok := f.p.relaunchTarget(f.src.nth(0), longRow2980("")); !ok {
		t.Fatal("control target must resolve")
	}
	f.sweep(t)
	if f.ended.terminations() != 1 || len(f.logged("session-ended-stop")) != 1 {
		t.Fatalf("valid control did not stop: %+v", f.events)
	}
}

func TestStopAfterEndSkipDedupePair3472(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	for _, tc := range []struct{ session, code string }{{"s1", "A"}, {"s1", "A"}, {"s1", "B"}, {"s1", "A"}, {"s2", "A"}} {
		f.p.skipStopAfterEnd("id-iris", tc.session, tc.code, "detail")
	}
	got := f.logged("session-ended-stop-skipped")
	if len(got) != 4 {
		t.Fatalf("skip events=%+v, want A,B,A,A on changed session", got)
	}
	for i, want := range []struct{ session, code string }{{"s1", "A"}, {"s1", "B"}, {"s1", "A"}, {"s2", "A"}} {
		if got[i].SessionID != want.session || got[i].Reason != want.code {
			t.Errorf("event %d=%+v, want %+v", i, got[i], want)
		}
	}
	// Another worker's write must not evict this worker's last pair.
	f.p.skipStopAfterEnd("other", "s9", "X", "detail")
	f.p.skipStopAfterEnd("id-iris", "s2", "A", "detail")
	if got := len(f.logged("session-ended-stop-skipped")); got != 5 {
		t.Fatalf("other worker's write evicted the standing pair: got %d events, want 5", got)
	}
	f.sweep(t)
	if len(f.logged("session-ended-stop")) != 1 {
		t.Fatalf("the control stop was not confirmed: %+v", f.events)
	}
	// The stop clears this worker's pair but retains the other worker's.
	f.p.skipStopAfterEnd("other", "s9", "X", "detail")
	if got := len(f.logged("session-ended-stop-skipped")); got != 5 {
		t.Fatalf("confirmed stop cleared another worker's pair: got %d events, want 5", got)
	}
	f.p.skipStopAfterEnd("id-iris", "s2", "A", "detail")
	if got := len(f.logged("session-ended-stop-skipped")); got != 6 {
		t.Fatalf("same pair must log again after confirmed stop: got %d events, want 6", got)
	}
}
