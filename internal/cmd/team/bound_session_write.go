package team

import (
	"context"
	"errors"
	"sync"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/cmdutil"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// BoundWorkerSession is the resolver behind the Agent-management writes that must be judged as
// the bound worker (cor:agt:080:35, V19: `agent model-group set|delete`, cli#3624). The server
// refuses a worker managing an Agent only when the session is SENT, so a bound worktree attaches
// it to the one mutation, per call and never as a client default (api.WithSession).
//
// An unbound worktree (or no worktree) is not an error: it returns a nil WorkerWriteContext and
// the caller sends as the person, who is the Agent's manager. Once a binding exists it is trusted
// only whole: an unreadable, incomplete or foreign-server binding is refused (exit 2, nothing
// sent). It never falls back to the person, which would record a worker's write as theirs. Unlike
// ownBoundSession, which returns "" and reads unbound, a write cannot be allowed to degrade.
//
// There is no --app comparison: who manages an Agent is not an App question, and the server alone
// judges the session. The returned function re-reads the binding immediately before the mutation
// and refuses if it changed since the resolve (a rebind during a confirmation prompt).
func BoundWorkerSession(f *cmdutil.Factory) func(context.Context) (cmdutil.WorkerWriteContext, error) {
	return func(ctx context.Context) (cmdutil.WorkerWriteContext, error) {
		b, _, err := readBindingFile(ctx)
		switch {
		case errors.Is(err, errNoWorktree), err == nil && b == nil:
			return nil, nil
		case err != nil:
			return nil, exitcode.Newf(exitcode.Usage, "cannot read this worktree's session binding (%v), so this write cannot tell whether it is a worker's; nothing was sent", err)
		}
		refuse := func(why string) error {
			return exitcode.Newf(exitcode.Usage, "this worktree has a session binding, but %s, so this write cannot be attributed to the worker; nothing was sent. Run it from a worktree bound to this server, or outside any bound worktree to act as yourself", why)
		}
		if b.SessionID == "" || b.WorkerID == "" || b.Server == "" {
			return nil, refuse("the binding is incomplete")
		}
		server, err := f.Server()
		if err != nil {
			return nil, err
		}
		if api.Endpoint(server) != api.Endpoint(b.Server) {
			return nil, refuse("it belongs to another server (not shown)")
		}
		snapshot := *b
		var mu sync.Mutex
		var latched error // the first failed verification stays failed for the rest of the run
		return func(mctx context.Context, _ ...string) (context.Context, error) {
			mu.Lock()
			defer mu.Unlock()
			if latched != nil {
				return nil, latched
			}
			now, _, err := readBindingFile(mctx)
			if err != nil || !sameWriteBinding(now, &snapshot) {
				latched = exitcode.Newf(exitcode.Usage, "this worktree's session binding changed during the run, so this write stopped before sending; nothing was sent")
				return nil, latched
			}
			// On every refusal the context is nil, never the person's: a caller that drops the
			// error fails closed instead of sending as them.
			return api.WithSession(mctx, snapshot.SessionID), nil
		}, nil
	}
}
