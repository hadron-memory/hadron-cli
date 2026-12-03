package team

import (
	"context"
	"errors"

	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// BindingSnapshot is the LOCAL-ONLY look at this worktree's worker-session binding that a write
// takes before a confirmation prompt and compares after it (cli#3624). It reads the binding file
// and sends no request, which is the point: the strict resolver sends a read of the session's end,
// and a prompt may be answered only before any request. The snapshot is "" for no worktree or no
// binding, and otherwise names the session, worker, App and server of the binding. An unreadable
// binding is an error (exit 2, nothing sent), so a write never starts from a binding it cannot
// read. Comparing the two snapshots catches a binding that was removed, created or replaced while
// the prompt waited; it narrows the window to the instant between the second snapshot and the
// send, and cannot close it.
func BindingSnapshot(*cmdutil.Factory) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		b, _, err := readBindingFile(ctx)
		switch {
		case errors.Is(err, errNoWorktree), err == nil && b == nil:
			return "", nil
		case err != nil:
			return "", exitcode.Newf(exitcode.Usage, "cannot read this worktree's session binding (%v), so this write cannot tell whether it is a worker's; nothing was sent", err)
		}
		return cmdutil.BindingSnapshotOf(b.SessionID, b.WorkerID, b.AppID, b.Server), nil
	}
}
