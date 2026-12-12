//go:build linux

package hostpoller

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// cli#3752, the real /proc scan: an interactive bash on a pty of its own, as
// Orca opens one beside a worktree. Each case states what the start scan
// (occupiedForStart) and the remove scan (occupied) say about it.

type ptyOutput struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *ptyOutput) Write(b []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(b)
}

func (o *ptyOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

// shellOnPTY starts bash with argv[1:] in dir on a fresh pty and waits until
// it has printed its prompt and answered a command (idle, at its prompt).
func shellOnPTY(t *testing.T, dir string, args ...string) (*exec.Cmd, *os.File, *ptyOutput) {
	t.Helper()
	c, master, out := spawnOnPTY(t, dir, args...)
	typeAndWait(t, master, out, "echo ready-$((1+1))", "ready-2")
	return c, master, out
}

// spawnOnPTY starts bash on a fresh pty without waiting for it.
func spawnOnPTY(t *testing.T, dir string, args ...string) (*exec.Cmd, *os.File, *ptyOutput) {
	t.Helper()
	requireProc(t, procRoot)
	master, slave, err := openPTY()
	if err != nil {
		t.Skipf("no pty here: %v", err)
	}
	c := exec.Command("bash", args...)
	c.Dir = dir
	c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "TERM=dumb"}
	c.Stdin, c.Stdout, c.Stderr = slave, slave, slave
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	_ = slave.Close()
	out := &ptyOutput{}
	go func() { _, _ = io.Copy(out, master) }()
	t.Cleanup(func() {
		_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		_ = c.Wait()
		_ = master.Close()
	})
	return c, master, out
}

func typeAndWait(t *testing.T, master *os.File, out *ptyOutput, line, want string) {
	t.Helper()
	if _, err := master.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "output "+want, func() bool { return strings.Contains(out.String(), want) })
}

func hasChild(pid int) bool {
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		if n, err := strconv.Atoi(e.Name()); err == nil {
			if ppid, _, ok := procStat(n); ok && ppid == pid {
				return true
			}
		}
	}
	return false
}

func orcaRcfile(t *testing.T) string {
	t.Helper()
	rc := filepath.Join(t.TempDir(), "shell-wrappers", "bf2baf02ac7f3ea4", "shell-ready", "bash", "rcfile")
	if err := os.MkdirAll(filepath.Dir(rc), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rc, []byte("PS1='$ '\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return rc
}

func workTree(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestStartScanIgnoresOnlyAnIdleOrcaShell3752(t *testing.T) {
	t.Run("idle Orca shell: start ignores it, remove still sees it", func(t *testing.T) {
		tree := workTree(t)
		c, _, _ := shellOnPTY(t, tree, "--rcfile", orcaRcfile(t))
		if got, err := occupiedForStart(tree); err != nil || got != "" {
			t.Errorf("start scan = %q, %v; an idle Orca shell must not occupy the tree", got, err)
		}
		if got, err := occupied(tree); err != nil || !strings.Contains(got, fmt.Sprintf("pid %d,", c.Process.Pid)) {
			t.Errorf("remove scan = %q, %v; worktree.remove must still see the shell", got, err)
		}
	})
	t.Run("a foreground child refuses", func(t *testing.T) {
		tree := workTree(t)
		c, master, _ := shellOnPTY(t, tree, "--rcfile", orcaRcfile(t))
		// The child leaves the tree, so only the shell can be the occupant.
		if _, err := master.WriteString("(cd / && exec sleep 300)\n"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the child", func() bool { return hasChild(c.Process.Pid) })
		if got, _ := occupiedForStart(tree); !strings.Contains(got, fmt.Sprintf("pid %d,", c.Process.Pid)) {
			t.Errorf("a shell running a foreground child must refuse the start, got %q", got)
		}
	})
	t.Run("a background child refuses", func(t *testing.T) {
		tree := workTree(t)
		c, master, out := shellOnPTY(t, tree, "--rcfile", orcaRcfile(t))
		typeAndWait(t, master, out, "(cd / && exec sleep 300) & echo bg-$((2+2))", "bg-4")
		waitFor(t, "the child", func() bool { return hasChild(c.Process.Pid) })
		if got, _ := occupiedForStart(tree); !strings.Contains(got, fmt.Sprintf("pid %d,", c.Process.Pid)) {
			t.Errorf("a shell with a background job must refuse the start, got %q", got)
		}
	})
	t.Run("a shell busy in a builtin refuses", func(t *testing.T) {
		// No child, still the foreground group: only the prompt state tells it
		// from an idle shell (blind F1, local P2 on #3757).
		tree := workTree(t)
		c, master, out := shellOnPTY(t, tree, "--rcfile", orcaRcfile(t))
		typeAndWait(t, master, out, "echo go-$((3+3)); while :; do :; done", "go-6")
		time.Sleep(200 * time.Millisecond)
		if hasChild(c.Process.Pid) {
			t.Fatal("the loop must be a builtin, with no child")
		}
		if got, _ := occupiedForStart(tree); !strings.Contains(got, fmt.Sprintf("pid %d,", c.Process.Pid)) {
			t.Errorf("a shell running a builtin loop must refuse the start, got %q", got)
		}
	})
	t.Run("a shell waiting in the read builtin refuses", func(t *testing.T) {
		tree := workTree(t)
		c, master, out := shellOnPTY(t, tree, "--rcfile", orcaRcfile(t))
		typeAndWait(t, master, out, "echo go-$((4+4)); read -r answer", "go-8")
		time.Sleep(200 * time.Millisecond)
		if got, _ := occupiedForStart(tree); !strings.Contains(got, fmt.Sprintf("pid %d,", c.Process.Pid)) {
			t.Errorf("a shell blocked in read must refuse the start, got %q", got)
		}
	})
	// Each terminal-mode guard is pinned alone: a builtin that leaves the
	// terminal looking like a prompt in every respect but one.
	for name, line := range map[string]string{
		"echo left on (read -n1)":          "read -rn1",
		"canonical mode left on (read -s)": "read -rs",
		"running, in raw mode, echo off":   "stty -icanon -echo; while :; do :; done",
	} {
		t.Run("a shell in a builtin with "+name+" refuses", func(t *testing.T) {
			tree := workTree(t)
			c, master, out := shellOnPTY(t, tree, "--rcfile", orcaRcfile(t))
			typeAndWait(t, master, out, "echo go-$((5+5)); "+line, "go-10")
			time.Sleep(300 * time.Millisecond)
			if got, _ := occupiedForStart(tree); !strings.Contains(got, fmt.Sprintf("pid %d,", c.Process.Pid)) {
				t.Errorf("must refuse the start, got %q", got)
			}
		})
	}
	t.Run("a non-interactive command on a terminal refuses", func(t *testing.T) {
		tree := workTree(t)
		c, _, _ := spawnOnPTY(t, tree, "--rcfile", orcaRcfile(t), "-c", "read -rsn1")
		waitFor(t, "the shell", func() bool { got, _ := occupied(tree); return got != "" })
		if got, _ := occupiedForStart(tree); !strings.Contains(got, fmt.Sprintf("pid %d,", c.Process.Pid)) {
			t.Errorf("a non-interactive shell is not an idle prompt and must refuse, got %q", got)
		}
	})
	t.Run("a shell that is not Orca's refuses", func(t *testing.T) {
		tree := workTree(t)
		c, _, _ := shellOnPTY(t, tree, "--norc", "--noprofile", "-i")
		if got, _ := occupiedForStart(tree); !strings.Contains(got, fmt.Sprintf("pid %d,", c.Process.Pid)) {
			t.Errorf("a human's own idle shell must still refuse the start, got %q", got)
		}
	})
	t.Run("an rcfile outside Orca's wrapper directory refuses", func(t *testing.T) {
		tree := workTree(t)
		rc := filepath.Join(t.TempDir(), "rcfile")
		if err := os.WriteFile(rc, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		c, _, _ := shellOnPTY(t, tree, "--rcfile", rc)
		if got, _ := occupiedForStart(tree); !strings.Contains(got, fmt.Sprintf("pid %d,", c.Process.Pid)) {
			t.Errorf("only Orca's wrapper rcfile counts; got %q", got)
		}
	})
	t.Run("an Orca-argv shell with no terminal refuses", func(t *testing.T) {
		requireProc(t, procRoot)
		tree := workTree(t)
		// bash reading a script from a pipe nobody writes to: Orca's argv, no
		// child, no controlling terminal, so not "the foreground of a terminal".
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
		c := exec.Command("bash", "--rcfile", orcaRcfile(t))
		c.Dir = tree
		c.Stdin = r
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		startFixture2078(t, c)
		var got string
		waitFor(t, "the shell", func() bool { got, _ = occupied(tree); return got != "" })
		if got, _ := occupiedForStart(tree); !strings.Contains(got, fmt.Sprintf("pid %d,", c.Process.Pid)) {
			t.Errorf("a shell with no terminal is not an idle terminal shell and must refuse, got %q", got)
		}
	})
	t.Run("an agent process refuses", func(t *testing.T) {
		requireProc(t, procRoot)
		tree := workTree(t)
		bin := filepath.Join(t.TempDir(), "claude")
		if err := os.Symlink(mustLookPath(t, "sleep"), bin); err != nil {
			t.Fatal(err)
		}
		c := exec.Command(bin, "300")
		c.Dir = tree
		startFixture2078(t, c)
		var got string
		waitFor(t, "the agent", func() bool { got, _ = occupiedForStart(tree); return got != "" })
		if !strings.Contains(got, fmt.Sprintf("pid %d,", c.Process.Pid)) {
			t.Errorf("an agent process must refuse the start, got %q", got)
		}
	})
}

func mustLookPath(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Skip(err)
	}
	return p
}

// Childlessness must be PROVEN: a live process whose stat cannot be read is
// not evidence of "no child" (local P2 on #3757); only a process that has
// vanished is skipped.
func TestChildFreeFailsClosedOnAnUnreadableStat3752(t *testing.T) {
	read := func(m map[int]error, ppids map[int]int) func(int) (int, error) {
		return func(pid int) (int, error) { return ppids[pid], m[pid] }
	}
	pids := []int{10, 11, 12}
	if !childFree(10, pids, read(nil, map[int]int{11: 1, 12: 1})) {
		t.Error("unrelated processes leave the shell childless")
	}
	if childFree(10, pids, read(nil, map[int]int{11: 10, 12: 1})) {
		t.Error("a child must be seen")
	}
	if !childFree(10, pids, read(map[int]error{11: fmt.Errorf("gone: %w", os.ErrNotExist)}, map[int]int{12: 1})) {
		t.Error("a process that vanished is not a child")
	}
	if childFree(10, pids, read(map[int]error{11: syscall.EACCES}, map[int]int{12: 1})) {
		t.Error("an unreadable live process must fail closed")
	}
	if childFree(10, pids, read(map[int]error{11: fmt.Errorf("malformed stat")}, map[int]int{12: 1})) {
		t.Error("an unparsable stat must fail closed")
	}
}
