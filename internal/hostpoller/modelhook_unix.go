//go:build !windows

package hostpoller

import "syscall"

// openNonblock keeps an open of a FIFO swapped in for a config file from
// hanging the poller.
const openNonblock = syscall.O_NONBLOCK
