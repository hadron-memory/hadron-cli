package hostpoller

import (
	"context"
	"fmt"
	"time"
)

// hadron-cli#2980: the stop after an agent-ended session.
//
// worker.end stops a stop_on_end: always worker's process (#2057 C2a), but the
// platform issues worker.end only for a session still open after the grace
// period. When the agent ends its own session first, nothing stopped it (the
// #2058 pilot: two workers idle at an empty prompt for 20+ minutes). This step
// of the relaunch sweep closes that gap: cor:agt:050:10 ("once the session has
// ended, by the worker or by end-session after the grace period, its host stops
// its process"), extended to an opt-in long-lived worker by Holger's ruling A of
// 2026-11-30, with the same four-part proof:
//
//   - cwd: the process is the agent this host launched, in the worker's one
//     desired worktree, for the session this host recorded it serving; the
//     worktree binding names no other worker or session (checked again under
//     the binding lock at the signal, by stopWorkerProcess);
//   - session ended: a fresh desired-state read about this worker shows no
//     open session;
//   - task finished: a fresh read finds no task assigned to the worker still
//     pending or started (one waiting on its child tasks included);
//   - tree clean: the worktree is a Git tree with no uncommitted changes.
//
// A worker the desired state holds (leave-alone, paused, team-paused, halted,
// resetting, retired, sweep off) or a short-lived one holding a task is
// skipped: only LONG_LIVED (RUNNING) and NO_OPEN_TASK (STOPPED) rows qualify,
// in the first read and the fresh one. Anything unknown is no stop.
//
// The stop is recorded in the host's own log (event kind session-ended-stop),
// never as a platform record: it is not a host operation the platform issued,
// and cor:agt:070:03's set of those is closed. The sweep's run record keeps
// the row's NO_OPEN_SESSION skip.
//
// The pass has no overall deadline and stops its candidates one at a time
// (hadron-cli#3449). It runs in the relaunch job's own goroutine, which the
// check-in never waits for and of which there is one at a time, so a slow pass
// delays later relaunch work and not the host's registration (cor:agt:070:01).
// Each step of a candidate is bounded by itself: the server reads by their
// request timeout, the Git reads by stopAfterEndTreeBound (plus gitWaitDelay
// for a process git left holding its output), the stop by its grace.
//
// Not covered: an agent this host did not launch, or launched before a
// restart (its session is not recorded, so its end cannot be proven). That
// is left to worker.end and to a person.

// sessionEndedStopKind is the host-log event kind of a stop on this path.
const sessionEndedStopKind = "session-ended-stop"

// sessionEndedStopType labels this path's log lines in the operation-type
// column. It is not a platform operation type.
const sessionEndedStopType = "session.ended"

// sessionEndedStopReason is the reason code of the stop's own event, beside the
// skip events' codes, so the family filters on one field.
const sessionEndedStopReason = "SESSION_ENDED"

// stopAfterEndTreeBound bounds the clean-tree proof's Git reads: nothing else
// would end one that hangs, and the pass behind it would hold every later
// relaunch. The deadline kills git; gitWaitDelay then ends the wait for any
// process git started that still holds the output.
const stopAfterEndTreeBound = 30 * time.Second

// stopAfterEndReason reports whether a desired row's reason lets the stop run:
// a long-lived worker the platform wants running, or a short-lived one with no
// open task. Every holding reason (and a null desired state) does not.
func stopAfterEndReason(row RelaunchWorker) bool {
	return (row.Desired == desiredRunning && row.Reason == reasonLongLived) || (row.Desired == desiredStopped && row.Reason == reasonNoOpenTask)
}

// sweepStopAfterEnd runs the stop for one desired row with no open session.
// It is quiet for a worker that is not a candidate (not always, or no live
// agent of this host's launch); every candidate that is not stopped logs why,
// when its reason changes (see skipStopAfterEnd), so a standing state does not
// repeat each pass.
func (p *Poller) sweepStopAfterEnd(ctx context.Context, d *RelaunchDependencies, initial RelaunchSnapshot, row RelaunchWorker) {
	if d.OpenTasks == nil || row.SessionID != "" {
		return
	}
	target, ref, w, token, ok := p.relaunchTarget(initial, row)
	if !ok || w.StopOnEnd != StopOnEndAlways {
		return
	}
	p.mu.Lock()
	agent := p.agents[row.WorkerID]
	session := p.agentSessions[row.WorkerID]
	tree, hasTree := p.agentTrees[row.WorkerID]
	p.mu.Unlock()
	if agent == nil {
		return
	}
	select {
	case <-agent.Done():
		return
	default:
	}
	skip := func(code, why string) { p.skipStopAfterEnd(row.WorkerID, session, code, why) }
	if session == "" {
		skip("SESSION_NOT_RECORDED", "the session the launched agent serves is not recorded (it has not bound, or this host restarted), so its end cannot be proven")
		return
	}
	if !stopAfterEndReason(row) {
		skip("DESIRED_HOLDS", fmt.Sprintf("the worker's desired state is %s (%s), which the stop leaves alone", orNone(row.Desired), row.Reason))
		return
	}
	if !hasTree {
		skip("WORKTREE_MISMATCH", fmt.Sprintf("the launched agent's worktree for %s is not recorded, so the process could not be verified", token))
		return
	}
	if tree != token {
		skip("WORKTREE_MISMATCH", fmt.Sprintf("the launched agent's worktree is not the worker's worktree %s, so the process could not be verified", token))
		return
	}
	release, err := p.reserveWorktreeLaunch(token)
	if err != nil {
		skip("LAUNCH_HOLDS_WORKTREE", "a launch holds the worktree: "+err.Error())
		return
	}
	defer release()
	// Session ended: a fresh read about this one worker, still the same
	// candidate, with no open session, resolving to the same worktree.
	fresh, err := d.Source.RelaunchWorker(ctx, initial.HostID, row.WorkerID)
	if err != nil {
		skip("FRESH_READ_FAILED", "the worker's desired state could not be re-read, so its session's end is not proven: "+p.relaunchCause(err.Error()))
		return
	}
	if fresh.AppID != initial.AppID || fresh.HostID != initial.HostID {
		skip("FRESH_READ_MISMATCH", "the re-read of the worker's desired state answered for another App or host, so its session's end is not proven")
		return
	}
	same := false
	for _, fw := range fresh.Workers {
		if fw.WorkerID != row.WorkerID {
			continue
		}
		if fw.SessionID != "" {
			skip("SESSION_OPEN", "a fresh read shows the worker has an open session")
			return
		}
		if !stopAfterEndReason(fw) {
			skip("FRESH_DESIRED_HOLDS", fmt.Sprintf("a fresh read shows the worker's desired state as %s (%s), which the stop leaves alone", orNone(fw.Desired), fw.Reason))
			return
		}
		next, nextRef, nextW, _, valid := p.relaunchTarget(fresh, fw)
		same = valid && next.Worktree == target.Worktree
		// The stop acts on the configuration as it reads now (a reload may
		// have changed the entry between the two reads): the fresh entry must
		// still be `always`.
		ref, w = nextRef, nextW
	}
	if !same {
		skip("FRESH_ROW_CHANGED", "a fresh read no longer shows the worker with the same worktree on this host")
		return
	}
	if w.StopOnEnd != StopOnEndAlways {
		skip("FRESH_NOT_ALWAYS", fmt.Sprintf("a fresh read shows the stop_on_end of the worker's entry is now %s", orNone(w.StopOnEnd)))
		return
	}
	// Task finished: a fresh read at the moment of the stop, about every task
	// assigned to the worker, not the one that just ended.
	open, err := d.OpenTasks(ctx, initial.AppID, row.WorkerID)
	if err != nil {
		skip("TASKS_UNREADABLE", "the worker's open tasks could not be read: "+err.Error())
		return
	}
	if open {
		skip("TASK_OPEN", "a task assigned to the worker is still pending or started")
		return
	}
	// Tree clean.
	treeState := d.TreeState
	if treeState == nil {
		treeState = GitTree
	}
	dir := p.config().WorktreePath(token)
	if dir == "" {
		skip("WORKTREE_UNRESOLVED", fmt.Sprintf("worktree %s did not resolve to a directory on this host at this poll", token))
		return
	}
	treeCtx, cancel := context.WithTimeout(ctx, stopAfterEndTreeBound)
	st, err := treeState(treeCtx, dir)
	cancel()
	switch {
	case err != nil:
		skip("TREE_UNREADABLE", fmt.Sprintf("the Git state of worktree %s could not be read: %v", token, err))
		return
	case !st.InGit:
		skip("TREE_NOT_GIT", fmt.Sprintf("worktree %s is not a Git tree, so it cannot be proven clean", token))
		return
	case st.Dirty:
		skip("TREE_DIRTY", fmt.Sprintf("worktree %s has uncommitted changes", token))
		return
	}
	op := Operation{Type: sessionEndedStopType, WorkerID: row.WorkerID}
	said, stopped := p.stopWorkerProcess(ctx, op, ref, w, session, agent)
	// Only the stop's own confirmation counts: an agent can be forgotten by
	// something else while this stop is declined. Any other answer (a binding
	// that moved under the lock, a stop not confirmed) is logged as not
	// stopped, with its own words.
	if !stopped {
		skip("STOP_NOT_CONFIRMED", "the stop was declined or not confirmed: "+said)
		return
	}
	if p.emit != nil {
		p.emit(Event{Time: p.now().UTC(), Kind: sessionEndedStopKind, Type: sessionEndedStopType, WorkerID: row.WorkerID, SessionID: session, Reason: sessionEndedStopReason,
			Detail: fmt.Sprintf("session %s ended with no open session left, no task pending or started, worktree %s clean: %s", session, token, said)})
	}
	p.mu.Lock()
	delete(p.stopAfterEndSkips, row.WorkerID)
	p.mu.Unlock()
}

// skipStopAfterEnd logs why a candidate was not stopped, when the worker's
// pair of session and reason code differs from the last one logged for it (one
// slot per worker): a standing reason logs once, one that returns after another
// logs again.
func (p *Poller) skipStopAfterEnd(workerID, session, code, why string) {
	// The key is the stable code, never the text: a reason that embeds an
	// error would otherwise change, and log again, on every pass.
	key := session + "\x00" + code
	p.mu.Lock()
	if p.stopAfterEndSkips == nil {
		p.stopAfterEndSkips = map[string]string{}
	}
	if p.stopAfterEndSkips[workerID] == key {
		p.mu.Unlock()
		return
	}
	p.stopAfterEndSkips[workerID] = key
	p.mu.Unlock()
	if p.emit != nil {
		p.emit(Event{Time: p.now().UTC(), Kind: "session-ended-stop-skipped", Type: sessionEndedStopType, WorkerID: workerID, SessionID: session, Reason: code, Detail: why})
	}
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
