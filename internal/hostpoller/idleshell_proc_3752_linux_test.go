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
	typeAndWait(t, master, out, "echo ready-$((1+1))", "ready-2")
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
	t.Run("an Orca shell with no terminal refuses", func(t *testing.T) {
		requireProc(t, procRoot)
		tree := workTree(t)
		c := exec.Command("bash", "--rcfile", orcaRcfile(t), "-c", "sleep 300")
		c.Dir = tree
		c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		startFixture2078(t, c)
		// bash -c with one command execs it: the process is now sleep, whose
		// argv is not an Orca shell's either way.
		waitFor(t, "the process", func() bool { got, _ := occupied(tree); return got != "" })
		if got, _ := occupiedForStart(tree); got == "" {
			t.Error("a process that is not an idle terminal shell must refuse the start")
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
