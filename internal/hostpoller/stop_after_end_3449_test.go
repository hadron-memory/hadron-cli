//go:build linux

package hostpoller

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/delivery"
)

// hadron-cli#3449: the follow-ups to the stop after an agent-ended session
// (hadron-cli#2980, #3445). The fixtures are #2980's.

// skipCodes is the stable code of every not-stopped line the host logged.
func (f *stopAfterEnd2980) skipCodes() []string {
	var out []string
	for _, e := range f.logged("session-ended-stop-skipped") {
		out = append(out, e.Reason)
	}
	return out
}

func (f *stopAfterEnd2980) onlySkip(t *testing.T, code string) Event {
	t.Helper()
	got := f.logged("session-ended-stop-skipped")
	if len(got) != 1 || got[0].Reason != code {
		t.Fatalf("skip codes = %v, want exactly [%s]: %+v", f.skipCodes(), code, got)
	}
	return got[0]
}

// reapedWhileDeclining3449 declines the stop while something else forgets the
// agent: the record's absence says nothing about whether this stop happened.
type reapedWhileDeclining3449 struct {
	*fakeAgent
	reap func()
}

func (a reapedWhileDeclining3449) TerminateWith(Authorize) (bool, string) {
	a.reap()
	return false, "declined before a signal"
}

// Item 1: a stop is logged only when the stop itself says it is confirmed.
func TestStopAfterEndLogsAStopOnlyOnItsOwnConfirmation3449(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	agent := reapedWhileDeclining3449{fakeAgent: f.ended, reap: func() { f.p.forgetAgent(Operation{WorkerID: "id-iris"}) }}
	f.p.mu.Lock()
	f.p.agents["id-iris"] = agent
	f.p.mu.Unlock()
	f.sweep(t)
	if got := f.logged("session-ended-stop"); len(got) != 0 {
		t.Fatalf("a declined stop was logged as a stop because the agent was forgotten meanwhile: %+v", got)
	}
	if e := f.onlySkip(t, "STOP_NOT_CONFIRMED"); !strings.Contains(e.Detail, "could not be confirmed stopped") || !strings.Contains(e.Detail, "declined before a signal") {
		t.Errorf("the skip must carry the stop's own words: %q", e.Detail)
	}
}

// Item 2: the desired-state values are named once. A literal elsewhere in the
// package is a second spelling the compiler cannot check.
func TestHostpollerNamesDesiredStateValuesOnce3449(t *testing.T) {
	values := map[string]bool{"RUNNING": true, "STOPPED": true, "LONG_LIVED": true, "NO_OPEN_TASK": true, "HOLDS_TASK": true}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	read := 0
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		read++
		ast.Inspect(file, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if s, err := strconv.Unquote(lit.Value); err == nil && values[s] {
					t.Errorf("%s: desired-state literal %s: use the package's constant", fset.Position(lit.Pos()), lit.Value)
				}
			}
			return true
		})
	}
	// A scan that found no sources would pass without looking at anything.
	if read < 10 {
		t.Fatalf("read only %d source files", read)
	}
}

// Item 3, the constraint (cor:agt:070:01): a sweep pass stuck in a candidate's
// read does not hold back the host's check-in.
func TestASlowStopAfterEndPassDoesNotDelayTheCheckIn3449(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var reads atomic.Int32
	srv := f.p.server.(*fakeServer)
	registrations := func() int {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return len(srv.regs)
	}
	f.p.relaunch.OpenTasks = func(context.Context, string, string) (bool, error) {
		reads.Add(1)
		once.Do(func() { close(entered) })
		<-release
		return true, nil
	}
	stepped := make(chan error, 1)
	go func() {
		for range 3 {
			if err := f.p.Step(context.Background()); err != nil {
				stepped <- err
				return
			}
		}
		stepped <- nil
	}()
	defer f.p.Wait()
	defer close(release)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the sweep never reached the task read")
	}
	select {
	case err := <-stepped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("three check-ins did not complete while the sweep pass was blocked")
	}
	// Each check-in reached the server, and the blocked pass stayed the only one.
	if n := registrations(); n != 3 {
		t.Errorf("registrations while the pass was blocked = %d, want 3", n)
	}
	if n := reads.Load(); n != 1 {
		t.Errorf("task reads = %d, want 1: a later tick must not start a second pass", n)
	}
}

// Item 3, the decision: no pass deadline, so every step of a candidate is
// bounded by itself. The Git read is the one that had no bound.
func TestStopAfterEndBoundsTheTreeRead3449(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	var left time.Duration
	bounded := false
	f.p.relaunch.TreeState = func(ctx context.Context, _ string) (GitTreeState, error) {
		if d, ok := ctx.Deadline(); ok {
			bounded, left = true, time.Until(d)
		}
		return GitTreeState{}, context.DeadlineExceeded
	}
	f.sweep(t)
	if !bounded || left <= 0 || left > 30*time.Second {
		t.Fatalf("the tree read must carry a deadline of at most 30s: bounded=%v left=%s", bounded, left)
	}
	f.notStopped(t, "the tree read ran out of time")
	f.onlySkip(t, "TREE_UNREADABLE")
}

// Item 4: the stop is off without an open-task read.
func TestStopAfterEndIsOffWithoutAnOpenTaskRead3449(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	f.p.relaunch.OpenTasks = nil
	f.sweep(t)
	f.notStopped(t, "no open-task read is wired")
	if f.src.workerReads != 0 || len(f.skipCodes()) != 0 {
		t.Fatalf("the path is off: reads=%d skips=%v", f.src.workerReads, f.skipCodes())
	}
}

// Item 4: a launch in flight for the worktree holds the stop back.
func TestStopAfterEndSkipsWhileALaunchHoldsTheWorktree3449(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	release, err := f.p.reserveWorktreeLaunch("repo/iris")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	f.sweep(t)
	f.notStopped(t, "a launch holds the worktree")
	f.onlySkip(t, "LAUNCH_HOLDS_WORKTREE")
	if f.src.workerReads != 0 {
		t.Errorf("nothing is read for a held worktree: %d reads", f.src.workerReads)
	}
}

// Item 4: a worktree that no longer resolves when the tree is to be read (a
// platform poll swapped the configuration) stops nothing.
func TestStopAfterEndSkipsAnUnresolvedWorktree3449(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	f.p.relaunch.OpenTasks = func(context.Context, string, string) (bool, error) {
		next := *f.p.config()
		next.platform, next.paths = true, map[string]string{}
		f.p.live.Store(&next)
		return false, nil
	}
	f.sweep(t)
	f.notStopped(t, "the worktree did not resolve")
	f.onlySkip(t, "WORKTREE_UNRESOLVED")
	if len(f.treeAsked) != 0 {
		t.Errorf("no directory, no Git read: %v", f.treeAsked)
	}
}

// Item 4: a worker with no launched agent of this host is no candidate, and
// says nothing.
func TestStopAfterEndIsQuietWithoutALaunchedAgent3449(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	f.p.forgetAgent(Operation{WorkerID: "id-iris"})
	f.sweep(t)
	f.notStopped(t, "no launched agent")
	if f.src.workerReads != 0 || len(f.skipCodes()) != 0 {
		t.Fatalf("not a candidate: reads=%d skips=%v", f.src.workerReads, f.skipCodes())
	}
}

// Item 4: a held worker is logged with the code of the read that held it.
func TestStopAfterEndLogsTheHeldWorkersSkipCode3449(t *testing.T) {
	paused := RelaunchWorker{WorkerID: "id-iris", Family: "claude", Desired: "STOPPED", Reason: "PAUSED", Worktrees: []string{"repo/iris"}}
	for _, row := range []RelaunchWorker{paused, {WorkerID: "id-iris", Family: "claude", Desired: "RUNNING", Reason: "HOLDS_TASK", Worktrees: []string{"repo/iris"}}} {
		f := newStopAfterEnd2980(t, row, StopOnEndAlways)
		f.sweep(t)
		f.notStopped(t, "held: "+row.Reason)
		f.onlySkip(t, "DESIRED_HOLDS")
	}
	g := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	first := g.src.nth
	g.src.nth = func(read int) RelaunchSnapshot {
		s := first(read)
		if read > 1 {
			s.Workers = []RelaunchWorker{paused}
		}
		return s
	}
	g.sweep(t)
	g.notStopped(t, "paused between the reads")
	g.onlySkip(t, "FRESH_DESIRED_HOLDS")
}

// Item 6: a failed fresh read keeps its cause, and an answer about another App
// or host is its own code.
func TestStopAfterEndFreshReadKeepsItsCause3449(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	f.src.failAt = 2
	f.sweep(t)
	f.notStopped(t, "the fresh read failed")
	if e := f.onlySkip(t, "FRESH_READ_FAILED"); !strings.Contains(e.Detail, "server unreachable") {
		t.Errorf("the read's error is lost: %q", e.Detail)
	}

	for name, change := range map[string]func(*RelaunchSnapshot){
		"another App":  func(s *RelaunchSnapshot) { s.AppID = "other-app" },
		"another host": func(s *RelaunchSnapshot) { s.HostID = "h2" },
	} {
		g := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
		first := g.src.nth
		g.src.nth = func(read int) RelaunchSnapshot {
			s := first(read)
			if read > 1 {
				change(&s)
			}
			return s
		}
		g.sweep(t)
		g.notStopped(t, "fresh read about "+name)
		g.onlySkip(t, "FRESH_READ_MISMATCH")
	}
}

// Item 6: the cause is scrubbed like every other local cause: no host key.
func TestStopAfterEndFreshReadCauseIsScrubbed3449(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	f.p.relaunch.Source = failingFreshRead3449{f.src, errors.New("refused for " + hostKey + "\nsecond line")}
	f.sweep(t)
	e := f.onlySkip(t, "FRESH_READ_FAILED")
	if strings.Contains(e.Detail, hostKey) || strings.Contains(e.Detail, "\n") || !strings.Contains(e.Detail, "[redacted]") {
		t.Errorf("the cause must be scrubbed: %q", e.Detail)
	}
}

type failingFreshRead3449 struct {
	RelaunchSource
	err error
}

func (s failingFreshRead3449) RelaunchWorker(context.Context, string, string) (RelaunchSnapshot, error) {
	return RelaunchSnapshot{}, s.err
}

// Item 7: the success event carries a reason, so the family filters uniformly.
func TestStopAfterEndSuccessEventCarriesAReason3449(t *testing.T) {
	f := newStopAfterEnd2980(t, longRow2980(""), StopOnEndAlways)
	f.sweep(t)
	got := f.logged("session-ended-stop")
	if len(got) != 1 || got[0].Reason != "SESSION_ENDED" {
		t.Fatalf("stop events = %+v, want one with Reason SESSION_ENDED", got)
	}
}

// Item 1: the scan path's answer is as explicit. Confirmed means a process was
// found and every one found was stopped, in every tree looked at.
func TestStopWorkerProcessConfirmsOnlyWhatItStopped3449(t *testing.T) {
	for name, tc := range map[string]struct {
		stops   []AgentStop
		binding delivery.Binding
		want    bool
	}{
		"all stopped":   {stops: []AgentStop{{PID: 7, Stopped: true}, {PID: 8, Stopped: true}}, want: true},
		"one unstopped": {stops: []AgentStop{{PID: 7, Stopped: true}, {PID: 8}}},
		"none found":    {},
		"tree not ours": {stops: []AgentStop{{PID: 7, Stopped: true}}, binding: delivery.Binding{WorkerID: "id-someone", SessionID: "x"}},
	} {
		p, _, host := testPoller(t)
		host.stops = tc.stops
		p.bound = func(string) delivery.Binding { return tc.binding }
		w, ok := p.config().Worker("iris")
		if !ok {
			t.Fatal("no iris")
		}
		said, got := p.stopWorkerProcess(context.Background(), Operation{WorkerID: "id-iris"}, "iris", w, "s1", nil)
		if got != tc.want {
			t.Errorf("%s: confirmed = %v, want %v (%s)", name, got, tc.want, said)
		}
	}
}

// Item 1: with two worktrees, one that was skipped or could not be looked at
// leaves the stop unconfirmed, whatever was stopped in the other.
func TestStopWorkerProcessAcrossWorktreesNeedsEveryOne3449(t *testing.T) {
	for name, arrange := range map[string]func(p *Poller, host *fakeHost){
		"second tree bound elsewhere": func(p *Poller, _ *fakeHost) {
			other := p.config().WorktreePath("repo/iris2")
			p.bound = func(dir string) delivery.Binding {
				if dir == other {
					return delivery.Binding{Unusable: true}
				}
				return delivery.Binding{}
			}
		},
		"second tree unreadable": func(_ *Poller, host *fakeHost) {
			calls := 0
			host.betweenCheckAndStop = func() {
				if calls++; calls == 2 {
					host.stops, host.stopErr = nil, errors.New("no /proc")
				}
			}
		},
		"both stopped": func(*Poller, *fakeHost) {},
		"nothing in the first tree, stopped in the second": func(_ *Poller, host *fakeHost) {
			calls := 0
			found := host.stops
			host.betweenCheckAndStop = func() {
				host.stops = found
				if calls++; calls == 1 {
					host.stops = nil
				}
			}
		},
	} {
		p, _, host := testPoller(t)
		w := p.startCfg.Workers["iris"]
		w.Worktrees = []string{"repo/iris", "repo/iris2"}
		p.startCfg.Workers["iris"] = w
		host.stops = []AgentStop{{PID: 7, Stopped: true}}
		p.bound = func(string) delivery.Binding { return delivery.Binding{} }
		arrange(p, host)
		said, got := p.stopWorkerProcess(context.Background(), Operation{WorkerID: "id-iris"}, "iris", w, "s1", nil)
		if want := name == "both stopped" || name == "nothing in the first tree, stopped in the second"; got != want {
			t.Errorf("%s: confirmed = %v, want %v (%s)", name, got, want, said)
		}
	}
}
