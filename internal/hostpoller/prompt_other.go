//go:build !linux && !windows

package hostpoller

// promptWaiting cannot read the shell's terminal state off Linux, so no shell
// is proven idle and the start refuses, as #1474 intends (#3752).
func promptWaiting(int, string) bool { return false }
