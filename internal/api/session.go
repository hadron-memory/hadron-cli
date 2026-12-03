package api

import "context"

// SessionHeader binds a request to a worker session (hadron-server#934,
// amending cor:aut:020:02). The server honors it only for a session the
// caller's own principal started and that is still active, and treats it as
// ATTRIBUTION, never a credential: it cannot widen what the caller may do.
const SessionHeader = "X-Hadron-Session"

type sessionKey struct{}

// WithSession marks every GraphQL request made with ctx as driven by the
// worker session id. It is deliberately per-CALL, never a client default: the
// header changes server behaviour (a heartbeat, and under hadron-server#1353
// the bound worker's own read state), so it rides only on the operations that
// ask for that, never every request a bound worktree makes. Chat reads use
// explicit advanceReadState:false (#817/server#1628); only the post-delivery
// mark may acknowledge what the CLI actually showed. Authored node/edge
// writes opt in through the command-local #821 hook; queries and maintenance
// operations keep their existing contexts.
// An empty id leaves ctx unchanged.
func WithSession(ctx context.Context, sessionID string) context.Context {
	if sessionID == "" {
		return ctx
	}
	return context.WithValue(ctx, sessionKey{}, sessionID)
}

// sessionFrom returns the session id WithSession stored, or "".
func sessionFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(sessionKey{}).(string)
	return id
}

// SessionIn is the worker session id a call's context carries ("" for none): what the request
// will attribute itself to, for a caller that must check the actor it is about to send as.
func SessionIn(ctx context.Context) string { return sessionFrom(ctx) }

// WithoutSession removes worker attribution from a host-maintenance call while
// preserving cancellation, deadlines and every unrelated context value.
// WithSession(ctx, "") intentionally does not clear an existing attribution.
func WithoutSession(ctx context.Context) context.Context {
	return context.WithValue(ctx, sessionKey{}, "")
}
