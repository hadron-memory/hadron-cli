//go:build windows

package hostpoller

// openNonblock: Windows has no FIFO to hang an open on.
const openNonblock = 0
