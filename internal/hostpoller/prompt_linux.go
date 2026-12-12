//go:build linux

package hostpoller

import (
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// promptWaiting reports whether the shell is positively waiting at its
// prompt, not busy in a builtin or blocked in one (#3752 blind F1, local P2):
// no child and the foreground group do not tell, since a builtin runs in the
// shell itself. Readline at the prompt holds its terminal in raw mode with
// echo off, and the shell is asleep (state S) reading it; a shell running a
// builtin loop is running (R), and `read` (canonical mode) and `read -n`
// (echo on) leave the terminal in a different mode. Anything not read
// positively is not waiting. Residual, accepted: a builtin that sleeps with
// the terminal in raw mode and echo off is indistinguishable from the prompt.
func promptWaiting(pid int, stat string) bool {
	i := strings.LastIndexByte(stat, ')')
	if i < 0 {
		return false
	}
	f := strings.Fields(stat[i+1:])
	if len(f) < 1 || f[0] != "S" {
		return false
	}
	tty, err := os.OpenFile("/proc/"+strconv.Itoa(pid)+"/fd/0", os.O_RDONLY|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer func() { _ = tty.Close() }()
	tio, err := unix.IoctlGetTermios(int(tty.Fd()), unix.TCGETS)
	if err != nil {
		return false
	}
	return tio.Lflag&unix.ICANON == 0 && tio.Lflag&unix.ECHO == 0
}
