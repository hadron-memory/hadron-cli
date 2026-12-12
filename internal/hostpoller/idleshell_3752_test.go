package hostpoller

import (
	"context"
	"strings"
	"testing"
)

// cli#3752: worker.start ignores ONE class of occupant, the idle shell Orca
// opens beside a worktree. worktree.remove, which deletes the directory the
// shell stands in, still refuses it.

const idleShellOccupant = "pid 257075, /bin/bash --rcfile /home/orca/.config/orca/shell-wrappers/bf2baf02ac7f3ea4/shell-ready/bash/rcfile"

// The start proceeds, launches once and records exactly one agent for the
// worker: the one live agent the health sweep and the roster read (the idle
// shell is no agent, so the worker is not dark after the start).
func TestWorkerStartIgnoresAnIdleOrcaShell3752(t *testing.T) {
	p, srv, host := testPoller(t)
	host.occupant, host.idleShell = idleShellOccupant, true
	srv.notDone["s1"] = 1
	srv.batches = [][]Operation{{startOp()}}
	step(t, p)
	if r := only(t, srv); r.outcome != Succeeded {
		t.Fatalf("an idle Orca shell must not refuse the start: %+v", r)
	}
	if len(host.launches) != 1 {
		t.Fatalf("launches = %d, want 1", len(host.launches))
	}
	st, err := LoadState(p.startCfg.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Agents) != 1 {
		t.Errorf("one live agent expected on the roster after the start, got %d: %+v", len(st.Agents), st.Agents)
	}
	if _, ok := st.Agents["id-iris"]; !ok {
		t.Errorf("the started worker is not recorded: %+v", st.Agents)
	}
}

// A reset_on_start worker starts with the idle shell present and resets: the
// reset keeps the directory, so the shell is unharmed.
func TestWorkerStartResetsWithAnIdleOrcaShell3752(t *testing.T) {
	p, srv, host := testPoller(t)
	withReset(p)
	host.occupant, host.idleShell = idleShellOccupant, true
	host.resetOut = ResetOutcome{Reset: true, Base: "origin/main (abc1234)"}
	srv.notDone["s1"] = 1
	srv.batches = [][]Operation{{startOp()}}
	step(t, p)
	if r := only(t, srv); r.outcome != Succeeded {
		t.Fatalf("%+v", r)
	}
	if len(host.resets) != 1 || len(host.launches) != 1 {
		t.Errorf("resets=%v launches=%d, want one each", host.resets, len(host.launches))
	}
}

// worktree.remove is unchanged: the idle shell still refuses it.
func TestWorktreeRemoveStillRefusesAnIdleOrcaShell3752(t *testing.T) {
	p, srv, host := testPoller(t)
	host.occupant, host.idleShell = idleShellOccupant, true
	srv.batches = [][]Operation{{removeOp()}}
	step(t, p)
	r := only(t, srv)
	if r.outcome != Failed || !strings.Contains(r.reason, "257075") {
		t.Fatalf("worktree.remove must still refuse and name the shell: %+v", r)
	}
	if len(host.removed) != 0 {
		t.Errorf("nothing may be removed: %v", host.removed)
	}
}

// The real host wires worker.start to the start scan, not the remove scan.
func TestExecHostOccupiedForStartIsTheStartScan3752(t *testing.T) {
	dir := t.TempDir()
	got, err := ExecHost{}.OccupiedForStart(context.Background(), dir)
	if err != nil || got != "" {
		t.Errorf("an empty tree is unoccupied: %q, %v", got, err)
	}
}
