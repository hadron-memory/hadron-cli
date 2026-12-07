// Package cmdutil provides the Factory injected into every command:
// lazily-resolved config, token store, and API client, plus the
// values of the persistent --json/--server/--app flags.
package cmdutil

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Khan/genqlient/graphql"

	"github.com/hadron-memory/hadron-cli/internal/api"
	"github.com/hadron-memory/hadron-cli/internal/auth"
	"github.com/hadron-memory/hadron-cli/internal/auth/store"
	"github.com/hadron-memory/hadron-cli/internal/config"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// WorkerWriteContext checks the captured binding immediately before a write.
// A target App learned by a preceding read can be checked against that SAME
// snapshot; it never resolves a new session after a rebind. The variadic
// arguments are those late-resolved target Apps (for example the App of a
// worker the command only finds after the initial check); none means the
// binding alone is re-verified.
type WorkerWriteContext func(context.Context, ...string) (context.Context, error)

type Factory struct {
	IOStreams  *output.IOStreams
	HTTPClient *http.Client

	// GraphQLRequestContext decorates individual authenticated generated calls.
	// The root installs the worktree attribution policy; queries stay unchanged.
	GraphQLRequestContext func(context.Context, *graphql.Request) context.Context
	// GraphQLRequestGuard may refuse an authenticated generated call before
	// anything is sent (cli#3091); its error is returned as is.
	GraphQLRequestGuard func(context.Context, *graphql.Request) error

	// InstructedContext is installed by the root. Explicit instruction commands
	// ask it to verify the worktree binding; ordinary calls never use it.
	InstructedContext func(context.Context) (context.Context, error)

	// BeginInstructedWrite is installed by the root (cli#1594). A command that
	// today writes as the person calls it before its first lookup, then calls
	// the returned function at send time for an instructed write's context:
	// the worker session when the binding is verified for the target App,
	// else the person's, with a note on stderr.
	BeginInstructedWrite func(context.Context) func(ctx context.Context, targetAppID, targetAppRef string) (context.Context, bool, error)

	// BeginServerTargetInstructedWrite snapshots a person-write binding before
	// confirmation. The server resolves the target App and owns its admission.
	BeginServerTargetInstructedWrite func(context.Context) func(context.Context) (context.Context, bool, error)

	// WorkerWriteSession is installed by the root (cli#1872). A command with an
	// opt-in --as-worker flag calls it BEFORE its first request. It resolves
	// this worktree's bound worker session strictly: no worktree, no binding,
	// an incomplete one, a binding for another server or another --app is an
	// error (exit 2) and no mutation is sent (comparing Apps may take a read);
	// it never falls back to the person.
	// The returned function runs immediately before each compile or approve
	// mutation, re-verifies the binding and returns the context carrying the
	// session. A resolved target App can be checked through that function against
	// the original snapshot too. Reads keep the plain context.
	WorkerWriteSession func(ctx context.Context, targetApps ...string) (WorkerWriteContext, error)

	// WorkerSessionIfBound is installed by the root (cli#2664). Like
	// WorkerWriteSession, but an unbound worktree is not an error: it returns a nil
	// WorkerWriteContext and the caller sends without a session. Once a binding
	// exists the strict rules apply.
	WorkerSessionIfBound func(ctx context.Context, targetApps ...string) (WorkerWriteContext, error)

	// BindingSnapshot is installed by the root (cli#3624): a local-only, request-free look at this
	// worktree's worker-session binding ("" when there is none), for a write that must prove the
	// binding did not change while a confirmation prompt waited.
	BindingSnapshot func(ctx context.Context) (string, error)

	// NoteApprovingAsPerson is installed by the root (cli#1843). An approval on
	// the default path calls it just before its mutation: from a worktree bound
	// to a worker session it prints one stderr note (once per run) that the
	// approval is the person's. withAsWorker says the command has --as-worker
	// to name. It changes nothing that is sent.
	NoteApprovingAsPerson func(ctx context.Context, withAsWorker bool)

	// Persistent flag values, bound by the root command.
	JSON       bool
	ServerFlag string
	AppFlag    string

	// Overridable for tests.
	ConfigFn     func() (*config.Config, error)
	TokenStoreFn func() store.Store

	// DeliveryPending collects the optional messages-waiting metadata of every
	// successful typed response (cli#1084); the entry point renders it once.
	DeliveryPending *api.DeliveryPendingRecorder

	// credentials records which kinds of credential this invocation actually
	// sent (cli#1624), so a refusal's remedy follows the request, not a second
	// token lookup at render time. Read it through Credentials().
	credentials     *api.CredentialLedger
	credentialsOnce sync.Once

	cfg        *config.Config
	tokenStore store.Store
}

func NewFactory() *Factory {
	return &Factory{
		IOStreams:    output.System(),
		HTTPClient:   &http.Client{Timeout: 30 * time.Second},
		ConfigFn:     config.Load,
		TokenStoreFn: store.Resolve,

		DeliveryPending: &api.DeliveryPendingRecorder{},
	}
}

func (f *Factory) Config() (*config.Config, error) {
	if f.cfg == nil {
		cfg, err := f.ConfigFn()
		if err != nil {
			return nil, err
		}
		f.cfg = cfg
	}
	return f.cfg, nil
}

// Server resolves the server base URL: --server flag, then
// HADRON_SERVER env, then config, then the hosted default.
func (f *Factory) Server() (string, error) {
	if f.ServerFlag != "" {
		return f.ServerFlag, nil
	}
	cfg, err := f.Config()
	if err != nil {
		return "", err
	}
	return cfg.Server(), nil
}

// App resolves the App context — the --app flag, then the config default —
// shape-checked and canonicalized (CanonicalAppRef, #540): what comes back is
// an App id or hrn:app:<root>:<slug>, never a value the server would refuse
// as "not fully qualified" in its own words.
// Empty means no App context, which the server treats as fine.
func (f *Factory) App() (string, error) {
	if f.AppFlag != "" {
		return CanonicalAppRef("--app", f.AppFlag)
	}
	cfg, err := f.Config()
	if err != nil {
		return "", err
	}
	// `hadron app set-active` refuses a malformed value at write time, so
	// this catches only a hand-edited config — but it catches it with the
	// remedy, where the server's refusal would name a GraphQL field the user
	// never saw (#540).
	app, err := CanonicalAppRef("the configured App context", cfg.App())
	if err != nil {
		return "", exitcode.Newf(exitcode.Usage, "%v (`hadron config get app` shows the configured value; `hadron app set-active <ref>` replaces it)", err)
	}
	return app, nil
}

// NoteAppIsContextOnly warns on stderr that an explicitly-passed --app did NOT
// scope this listing (#383). `--app` is the persistent App-CONTEXT flag, not a
// filter, so `agent list --app <A>` returns the same rows for every <A> —
// which is how an agent installed only in another org's App came to be
// printed as though it were on this team.
//
// Only the explicit flag triggers the note: a configured default App is
// ambient context nobody passed expecting a filter, so noting it on every
// invocation would be pure noise. Stderr keeps the --json stdout contract
// untouched.
func (f *Factory) NoteAppIsContextOnly(scope string) {
	if f.AppFlag == "" {
		return
	}
	fmt.Fprintf(f.IOStreams.ErrOut,
		"note: --app sets the App context and does NOT scope this listing — these are %s, not the App's roster. Use `hadron app agent list %s` for the installed agents, or `hadron team worker list --app %s` for the staff.\n",
		scope, f.AppFlag, f.AppFlag)
}

func (f *Factory) TokenStore() store.Store {
	if f.tokenStore == nil {
		f.tokenStore = f.TokenStoreFn()
	}
	return f.tokenStore
}

// Token returns the active token and its source for the resolved
// server ("" source when unauthenticated). HADRON_TOKEN is checked
// before the token store so CI never triggers a keyring probe.
func (f *Factory) Token() (string, auth.TokenSource, error) {
	if env := os.Getenv(store.EnvToken); env != "" {
		return env, auth.SourceEnv, nil
	}
	server, err := f.Server()
	if err != nil {
		return "", auth.SourceNone, err
	}
	// Admin impersonation: a LIVE stored impersonation token supersedes the
	// admin's own credential (so every command runs read-only as the target).
	// HADRON_TOKEN still wins above — an explicit env credential is never
	// silently overridden. An expired stored token is deleted inside
	// ResolveImpersonationToken and we fall through to the real credential.
	if impToken := auth.ResolveImpersonationToken(f.TokenStore(), server); impToken != "" {
		return impToken, auth.SourceImpersonation, nil
	}
	// A corrupt/unreadable store surfaces as an error here rather than a false
	// SourceNone, so a broken auth.json fails loud instead of "not signed in" (#125).
	return auth.ResolveToken(f.TokenStore(), server)
}

// Credentials returns this invocation's sent-credential record (cli#1624),
// creating it on first use. Every client that sends a credential records its
// kind here at send time; it never chooses which credential is sent.
func (f *Factory) Credentials() *api.CredentialLedger {
	f.credentialsOnce.Do(func() {
		if f.credentials == nil {
			f.credentials = &api.CredentialLedger{}
		}
	})
	return f.credentials
}

// CredentialKindFor maps where Token() found the token to the kind recorded
// when it is sent. SourceNone sends no credential and maps to "".
func CredentialKindFor(source auth.TokenSource) api.CredentialKind {
	switch source {
	case auth.SourceStore:
		return api.CredentialStoredUser
	case auth.SourceEnv:
		return api.CredentialEnv
	case auth.SourceImpersonation:
		return api.CredentialImpersonation
	}
	return ""
}

// GraphQLClient returns an authenticated genqlient client, failing
// with the AuthRequired exit code when no credentials are present.
func (f *Factory) GraphQLClient() (graphql.Client, error) {
	return f.graphQLClient(f.HTTPClient)
}

// SlowGraphQLClient is GraphQLClient for an operation the server may take
// longer than the ordinary timeout to answer (a server-run model call, cli#3671):
// the request waits at least min. Everything else is the same.
func (f *Factory) SlowGraphQLClient(min time.Duration) (graphql.Client, error) {
	return f.graphQLClient(withHTTPTimeout(f.HTTPClient, min))
}

// withHTTPTimeout returns a copy of c that waits at least min. A zero timeout
// means none, and stays none; a nil c is the client default with min.
func withHTTPTimeout(c *http.Client, min time.Duration) *http.Client {
	if c == nil {
		return &http.Client{Timeout: min}
	}
	out := *c
	if out.Timeout > 0 && out.Timeout < min {
		out.Timeout = min
	}
	return &out
}

func (f *Factory) graphQLClient(httpClient *http.Client) (graphql.Client, error) {
	server, err := f.Server()
	if err != nil {
		return nil, err
	}
	token, source, err := f.Token()
	if err != nil {
		return nil, err
	}
	if source == auth.SourceNone {
		return nil, exitcode.Newf(exitcode.AuthRequired, "not signed in to %s — run `hadron auth login` or set %s", server, store.EnvToken)
	}
	client, err := api.NewClient(server, token, httpClient, api.WithDeliveryPending(f.DeliveryPending),
		api.WithCredentialSent(f.Credentials(), CredentialKindFor(source)))
	if err != nil {
		return nil, err
	}
	if f.GraphQLRequestContext != nil {
		return &requestContextClient{inner: client, context: f.GraphQLRequestContext, guard: f.GraphQLRequestGuard}, nil
	}
	return client, nil
}

// PublicGraphQLClient returns a client for the server's PUBLIC surface. It
// attaches credentials when they exist but does NOT require them, so a query
// the server serves anonymously still works when signed out.
//
// authenticated reports whether credentials were attached — a caller can then
// say which surface the answer came from instead of implying it was privileged.
// A corrupt token store still errors rather than silently degrading to
// anonymous (#125): failing loud beats a confusing half-answer.
func (f *Factory) PublicGraphQLClient() (client graphql.Client, authenticated bool, err error) {
	server, err := f.Server()
	if err != nil {
		return nil, false, err
	}
	token, source, err := f.Token()
	if err != nil {
		return nil, false, err
	}
	if source == auth.SourceNone {
		// NewClient sends no bearer for an empty token, and RequireSecureURL
		// permits plain http when there are no credentials to leak.
		token = ""
	}
	c, err := api.NewClient(server, token, f.HTTPClient, api.WithDeliveryPending(f.DeliveryPending),
		api.WithCredentialSent(f.Credentials(), CredentialKindFor(source)))
	if err != nil {
		return nil, false, err
	}
	return c, token != "", nil
}

// requestContextClient keeps the hook above the existing transport, so bearer,
// redirect and session-security rules remain identical.
type requestContextClient struct {
	inner   graphql.Client
	context func(context.Context, *graphql.Request) context.Context
	guard   func(context.Context, *graphql.Request) error
}

func (c *requestContextClient) MakeRequest(ctx context.Context, req *graphql.Request, resp *graphql.Response) error {
	if c.guard != nil {
		if err := c.guard(ctx, req); err != nil {
			return err
		}
	}
	return c.inner.MakeRequest(c.context(ctx, req), req, resp)
}

// AsWorkerFlagUsage is the one description of --as-worker on every command
// that has it (cli#1872).
const AsWorkerFlagUsage = "send this worktree's bound worker session with the compile/approve mutations, so the server judges a signed bootprompt.compile.approve grant (default: act as you, no session header)"

// AsWorkerCompileFlagUsage is --as-worker on the compile commands (cli#3433):
// since hadron-server#5453 a worker-session compile needs no grant.
const AsWorkerCompileFlagUsage = "send this worktree's bound worker session with the compile mutation: it writes a new unapproved revision of an existing compiled node where the session may write that node's memory, with no grant (default: act as you, no session header)"

// NoteApproval prints the cli#1843 note on the default (person) approval path;
// a Factory without the hook prints nothing.
func (f *Factory) NoteApproval(ctx context.Context, withAsWorker bool) {
	if f.NoteApprovingAsPerson != nil {
		f.NoteApprovingAsPerson(ctx, withAsWorker)
	}
}

// ResolveWorkerWrite resolves the --as-worker session before any request. The
// returned function wraps one mutation's context. targetApps are App refs the
// command names beyond --app/context (a positional <app>, cli#1887): each must
// be the binding's App or the resolve refuses. The returned guard also accepts
// target App refs learned later, checking them against the original snapshot.
// ResolveWorkerSessionIfBound resolves the session a reveal sends, if this
// worktree is bound (nil when it is not). See WorkerSessionIfBound.
func (f *Factory) ResolveWorkerSessionIfBound(ctx context.Context, targetApps ...string) (WorkerWriteContext, error) {
	if f.WorkerSessionIfBound == nil {
		return nil, nil
	}
	return f.WorkerSessionIfBound(ctx, targetApps...)
}

// ResolveWorkerSessionIfBoundForPersonOnly is ResolveWorkerSessionIfBound for a write
// that has no --as-worker flag (cli#3623): subject names the write in the
// resolver's refusals, and remedy says how to make it as yourself instead.
// This selects diagnostic wording only: it neither refuses a bound session nor
// changes attribution. The server decides whether the bound write is allowed.
func (f *Factory) ResolveWorkerSessionIfBoundForPersonOnly(ctx context.Context, subject, remedy string, targetApps ...string) (WorkerWriteContext, error) {
	ctx = context.WithValue(ctx, workerWriteDiagnosticFlagKey{}, subject)
	ctx = context.WithValue(ctx, workerWriteRemedyKey{}, remedy)
	ctx = context.WithValue(ctx, personOnlyWorkerWriteKey{}, true)
	return f.ResolveWorkerSessionIfBound(ctx, targetApps...)
}

// BindingSnapshotOf builds a binding snapshot string; BindingSnapshotSession reads the session id
// back out of one ("" for the empty, unbound snapshot). One definition, so the writer
// (team.BindingSnapshot) and a reader that must compare the resolver's actual session with the
// approved snapshot (cli#3624) cannot drift apart.
func BindingSnapshotOf(session, worker, app, server string) string {
	return session + "|" + worker + "|" + app + "|" + server
}

func BindingSnapshotSession(snapshot string) string {
	session, _, _ := strings.Cut(snapshot, "|")
	return session
}

// TakeBindingSnapshot returns the worktree's binding snapshot; "" when the factory has no
// resolver installed (a bare test factory), which compares equal to itself.
func (f *Factory) TakeBindingSnapshot(ctx context.Context) (string, error) {
	if f.BindingSnapshot == nil {
		return "", nil
	}
	return f.BindingSnapshot(ctx)
}

func (f *Factory) ResolveWorkerWrite(ctx context.Context, targetApps ...string) (WorkerWriteContext, error) {
	if f.WorkerWriteSession == nil {
		return nil, exitcode.Newf(exitcode.Usage, "%s is unavailable here (no worker-session resolver); nothing was sent", WorkerWriteDiagnosticFlag(ctx))
	}
	return f.WorkerWriteSession(ctx, targetApps...)
}

// workerWriteDiagnosticFlagKey carries display wording only, never authority.
type workerWriteDiagnosticFlagKey struct{}

// ResolveWorkerWriteForFlag uses the same strict resolver with the invoking
// flag's diagnostic wording. It does not rewrite errors or their input values.
func (f *Factory) ResolveWorkerWriteForFlag(ctx context.Context, flag string, targetApps ...string) (WorkerWriteContext, error) {
	return f.ResolveWorkerWrite(context.WithValue(ctx, workerWriteDiagnosticFlagKey{}, flag), targetApps...)
}

// WorkerWriteDiagnosticFlag is captured by the strict resolver for its errors.
// Existing --as-worker callers retain their exact default wording.
func WorkerWriteDiagnosticFlag(ctx context.Context) string {
	if flag, ok := WorkerWriteSubject(ctx); ok {
		return flag
	}
	return "--as-worker"
}

// WorkerWriteSubject is the wording a caller set for the write, if any.
func WorkerWriteSubject(ctx context.Context) (string, bool) {
	flag, ok := ctx.Value(workerWriteDiagnosticFlagKey{}).(string)
	return flag, ok && flag != ""
}

// workerWriteRemedyKey carries display wording only, never authority.
type workerWriteRemedyKey struct{}

// WorkerWriteRemedy is how the resolver's refusals tell the caller to act as
// themselves: dropping the flag, unless the caller named another way.
func WorkerWriteRemedy(ctx context.Context) string {
	if remedy, ok := ctx.Value(workerWriteRemedyKey{}).(string); ok && remedy != "" {
		return remedy
	}
	return "drop " + WorkerWriteDiagnosticFlag(ctx) + " to act as yourself"
}

// personOnlyWorkerWriteKey selects diagnostics for writes refused from worker sessions; it carries no authority.
type personOnlyWorkerWriteKey struct{}

// PersonOnlyWorkerWrite reports whether the caller needs an unbound-worktree remedy.
func PersonOnlyWorkerWrite(ctx context.Context) bool {
	v, _ := ctx.Value(personOnlyWorkerWriteKey{}).(bool)
	return v
}
