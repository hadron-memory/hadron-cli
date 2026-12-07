package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Khan/genqlient/graphql"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/output"
)

// serverError renders a GraphQL failure as the server's own message and
// nothing else, while keeping the original error reachable through Unwrap.
//
// It exists because `gqlerror.Error.Error()` is not a message, it is a
// DEVELOPER rendering of one (#566):
//
//	<file>:<line>: <path> <message>
//
// and every part of that prefix is meaningless to the person reading it.
// `input` is gqlparser's FALLBACK filename — what it prints when the error
// carries no `file` extension, which ours never do — the line number is a
// position in a document the user never wrote, and the path is the GraphQL
// field an argument landed in, a name they never typed, which reads as though
// some unrelated argument is at fault:
//
//	hadron: input:3: workers workers URN "hadron-dev-team" is not fully qualified.
//
// Two things about that are worse than they look, both measured rather than
// reasoned. The field name appears TWICE when the server's own message opens
// with it — as the `workers` and `memory` refusals in #566 do; how common that
// is across every resolver was not measured and is not claimed here. And the
// prefix is NOT conditional on the server sending locations: `Error()` writes
// the filename and `": "` unconditionally, so an error with no locations and no
// path still renders as `input: <message>`. There is no shape of gqlerror that
// escapes it.
//
// One path leaks differently and is worth knowing about, because a fix aimed at
// the prefix alone would miss it: a non-200 arrives as `graphql.HTTPError`,
// whose own rendering is `returned error <status>: <the entire raw JSON body>`.
// Cleaning keys on the ENVELOPE rather than on the prefix, so it reaches both.
//
// Unwrap is the load-bearing half. HasErrorCode, WorkerTakenDetail,
// DescendantCount and every other extensions reader runs `errors.As` over this
// chain, and several of them are documented as "call it BEFORE MapError wraps"
// — which stays true only because wrapping preserves the chain. Replacing the
// error instead of wrapping it would turn each of those into a silent
// always-false.
type serverError struct {
	msg string
	err error
}

func (e *serverError) Error() string { return e.msg }
func (e *serverError) Unwrap() error { return e.err }

// ServerMessages returns the server's own message for each GraphQL error in
// err, with genqlient's location/path rendering left off. Empty when err
// carries no GraphQL errors at all — a transport failure or a raw HTTP body —
// which is the caller's signal to fall back to err.Error().
func ServerMessages(err error) []string {
	var msgs []string
	for _, e := range graphQLErrors(err) {
		if e != nil && e.Message != "" {
			msgs = append(msgs, strings.TrimSpace(e.Message))
		}
	}
	return msgs
}

// ServerMessage returns the FIRST server message in err, or "" when there is
// none. For a caller rendering one line about one failure; MapError joins the
// whole list instead, because dropping the others would hide them.
func ServerMessage(err error) string {
	if msgs := ServerMessages(err); len(msgs) > 0 {
		return msgs[0]
	}
	return ""
}

// CommentRecoveryDetails returns the bounded recovery fields published by
// comment refusals. Keep unrelated or arbitrary extensions out of curated output.
func CommentRecoveryDetails(err error) map[string]any {
	for _, e := range graphQLErrors(err) {
		code := extensionCode(e)
		if !strings.HasPrefix(code, "COMMENT_") && code != "NODE_WRITE_CONFLICT" {
			continue
		}
		details := map[string]any{"code": code}
		for _, key := range []string{"currentRevision", "threadId", "class"} {
			if value, ok := e.Extensions[key]; ok {
				switch value.(type) {
				case nil, string, int, int64, float64, json.Number:
					details[key] = value
				}
			}
		}
		if len(details) > 1 {
			return details
		}
	}
	return nil
}

// OpenThreadConflictID reads a createComment refusal for `comment add`
// (cli#1690): it returns the existing thread's id only when the FIRST GraphQL
// error carries the typed code COMMENT_OPEN_THREAD_EXISTS and a non-empty
// string extensions.threadId. Anything else — another code, the conflict code
// without a usable threadId, the conflict as a later error, message text that
// merely mentions it — is not a recoverable conflict. A 5xx envelope is
// excluded too: it is not proof the write was refused (FromNon200Envelope).
// Call it on the error MapError returned or on the raw one; both keep the chain.
func OpenThreadConflictID(err error) (string, bool) {
	if err == nil || FromNon200Envelope(err) {
		return "", false
	}
	list := graphQLErrors(err)
	if len(list) == 0 || extensionCode(list[0]) != "COMMENT_OPEN_THREAD_EXISTS" {
		return "", false
	}
	id, ok := list[0].Extensions["threadId"].(string)
	// The id is printed in add's headline and in its reply-failure text, and it
	// is the reference the reply is sent to, so it cannot be cleaned: one with
	// control, format or separator characters (or past the one-line bound) is
	// not a usable thread, and the original refusal stands.
	if !ok || id == "" || output.SafeLine(id, 256) != id {
		return "", false
	}
	return id, true
}

// threadError names the intended thread without claiming that an uncertain
// reply was not recorded. Unwrap preserves exit and server-code metadata.
type threadError struct {
	error
	thread string
}

func (e *threadError) Error() string {
	if replyRefusedBeforeWrite(e.error) {
		return fmt.Sprintf("reply to your open thread %s failed: %s", e.thread, e.error.Error())
	}
	return fmt.Sprintf("reply to your open thread %s: outcome is unknown; read the thread before retrying: %s", e.thread, e.error.Error())
}

// Only established pre-write reply refusals prove that the reply did not land.
// COMMENT_NOT_FOUND is deliberately absent: post-commit projection can raise it.
func replyRefusedBeforeWrite(err error) bool {
	if FromNon200Envelope(err) {
		return false
	}
	list := graphQLErrors(err)
	if len(list) == 0 {
		return false
	}
	for _, item := range list {
		if item == nil || len(item.Path) > 1 {
			return false
		}
		switch extensionCode(item) {
		case "COMMENT_FORBIDDEN", "COMMENT_IMPERSONATION_REFUSED", "COMMENT_BODY_INVALID", "COMMENT_DELETED":
		default:
			return false
		}
	}
	return true
}
func (e *threadError) Unwrap() error    { return e.error }
func (e *threadError) ThreadID() string { return e.thread }

// WithThreadID wraps err so it names thread. A nil err stays nil.
func WithThreadID(err error, thread string) error {
	if err == nil {
		return nil
	}
	return &threadError{error: err, thread: thread}
}

// reportingError scopes preservation of any server refusal code to this operation.
type reportingError struct{ error }

func (e *reportingError) Unwrap() error       { return e.error }
func MapWorkerReportingError(err error) error { return &reportingError{MapError(err)} }

// WorkerReportingDetails preserves the server's refusal code without forwarding
// arbitrary extension payloads. The numeric CLI exit code remains separate.
func WorkerReportingDetails(err error) map[string]any {
	var operation *reportingError
	scoped := errors.As(err, &operation)
	for _, e := range graphQLErrors(err) {
		code := extensionCode(e)
		if code != "" && (scoped || strings.HasPrefix(code, "WORKER_REPORTS_TO_")) {
			return map[string]any{"code": code}
		}
	}
	return nil
}

// hasStructuredEnvelope reports whether a GraphQL error list looks like one the
// SERVER composed, rather than one genqlient synthesised from a body it could
// not parse.
//
// The distinction is load-bearing on the HTTPError path (PR #581 review, Codex
// P2). genqlient parses the body itself and, when it is not JSON, builds a
// one-entry list holding the WHOLE BODY as the message — `internal/api/client.go`
// documents this, because classifyTransport was caught by the same thing:
//
//	Errors: gqlerror.List{&gqlerror.Error{Message: string(respBody)}}
//
// `bearerDoer` only intercepts responses at or above 500, so a proxy's HTML
// 401/403/404 reaches here intact. Cleaning that entry would emit the raw HTML
// and DROP the status — measured before fixing:
//
//	raw:     returned error 404: {"data":null,"errors":[{"message":"<html>…"}]}
//	cleaned: <html><head><title>404 Not Found</title></head><body>nginx</body></html>
//
// which is worse than the leak #566 exists to fix: the reader loses the one
// fact that would have told them a proxy answered rather than the API.
//
// The test is structural, and deliberately asks whether ANY entry carries
// extensions, a location or a path — the three things a real GraphQL response
// supplies and a synthesised one cannot have. A genuine envelope with none of
// them keeps the HTTP rendering, which is the safe direction to be wrong in:
// it costs a tidier message, where the other way costs the status.
func hasStructuredEnvelope(list gqlerror.List) bool {
	for _, e := range list {
		if e == nil {
			continue
		}
		if len(e.Extensions) > 0 || len(e.Locations) > 0 || len(e.Path) > 0 {
			return true
		}
	}
	return false
}

// cleaned wraps err so it renders as the server's message(s) and nothing else.
// An error with no GraphQL messages is returned unchanged rather than
// flattened: a transport failure's own text is the only text there is.
func cleaned(err error) error {
	// A non-200 is the one shape whose "envelope" may be genqlient's own
	// invention; see hasStructuredEnvelope. A bare gqlerror.List got there by
	// genqlient parsing real JSON, so it needs no such guard.
	var httpErr *graphql.HTTPError
	if errors.As(err, &httpErr) && !hasStructuredEnvelope(graphQLErrors(err)) {
		return err
	}
	msgs := ServerMessages(err)
	if len(msgs) == 0 {
		return err
	}
	// Joined, not first-wins. A multi-error response means several things were
	// refused, and showing one silently discards the rest — the caller then
	// fixes what they were told about and fails again on what they were not.
	return &serverError{msg: strings.Join(msgs, "; "), err: err}
}

// MapError converts transport and GraphQL errors into CodedErrors so
// the root command can derive the documented exit code. Codes come
// from hadron-server's Apollo resolvers (extensions.code).
//
// It is also the ONE place the server's refusal is rendered for a human
// (#566). Every `exitcode.New` below wraps through `cleaned`, so the message
// that reaches `hadron: %s` — and the `--json` error envelope, which renders
// the same string — is what the server said, with none of genqlient's
// document-location scaffolding around it.
// FederatedRefsNotSupported is the CLI's own text for FEDERATION_NOT_SUPPORTED
// (cor:urn:010:02, cli#3615): a complete URN ending in @<instance> names
// another Hadron server, which no server serves yet. Fixed here, never the
// server's wording; the client-side App-ref pre-check (cli#3636) reuses it.
const FederatedRefsNotSupported = "references to another Hadron server (federated refs, a URN ending in @<instance>) are not supported yet; use a reference to this server"

func MapError(err error) error {
	mapped := mapError(err)
	// Conceal only the presentation after the established transport/code
	// classification, including preclassified errors; never remap a coded failure.
	if d := AuthoringAttestationDetails(err); d != nil && d["taskAccess"] != "READABLE" {
		return exitcode.New(exitcode.FromError(mapped), &serverError{msg: "the authoring task is unreadable or unusable; an owner must fix access or the rule", err: err})
	}
	return mapped
}

func mapError(err error) error {
	if err == nil {
		return nil
	}
	// Already classified — a client-side refusal from a helper that routes
	// writes (UpdateNodeByKind, cli#714). Re-mapping would lose its code.
	var coded *exitcode.CodedError
	if errors.As(err, &coded) {
		return err
	}
	// cli#3603: a validation-shaped 5xx is the server failing, not the
	// caller's input. This precedes every caller-blaming mapping below (a typed
	// code in the same envelope must not turn it into a Usage error or a
	// "fix your input" hint): exit 1 with the server's own message. An
	// internal fault keeps its own class (#898), also ahead of those mappings.
	if FromNon200Envelope(err) && validationShaped(err) {
		if id, ok := classifyInternalFault(err); ok {
			return NewInternalFaultError(id, err)
		}
		return exitcode.New(exitcode.Error, cleaned(err))
	}
	// S11: ticker subscription is incompatible with the worker's lifecycle,
	// not a permission or transport failure. Keep the original error chain so
	// JSON metadata and callers can still identify the server refusal.
	if HasErrorCode(err, "TICKER_ON_SHORT_LIVED") {
		return exitcode.New(codeForExtension("TICKER_ON_SHORT_LIVED"), &serverError{
			msg: "a short-lived worker is woken by its tasks, not by tickers",
			err: err,
		})
	}

	// cli#3615 (cor:urn:010:02, hadron-server#5993): a ref to another Hadron
	// server. A usage error like URN_NOT_QUALIFIED, shown in the CLI's fixed
	// words (the code name is Proposed, the server's sentence may change), and
	// the code kept on the error so every command's --json carries serverCode.
	if HasErrorCode(err, "FEDERATION_NOT_SUPPORTED") {
		return WithCode(exitcode.New(codeForExtension("FEDERATION_NOT_SUPPORTED"), &serverError{msg: FederatedRefsNotSupported, err: err}), "FEDERATION_NOT_SUPPORTED")
	}

	// cli#2206: a task's run settings the server refused. The reason names
	// which rule (MODEL_OUTSIDE_FAMILY, FAMILY_EXCLUDED, TIER_BELOW_MINIMUM,
	// BAD_VALUE, ...); it depends on the task's requirements, so the server
	// judges it and the CLI shows it. A usage error: the caller fixes the input.
	if HasErrorCode(err, "TASK_RUN_SETTINGS_INVALID") {
		reason := ""
		for _, e := range graphQLErrors(err) {
			if e != nil && extensionCode(e) == "TASK_RUN_SETTINGS_INVALID" {
				reason, _ = e.Extensions["reason"].(string)
				break
			}
		}
		msg := "the task's run settings were refused"
		if reason != "" {
			msg += ": " + reason
		}
		return exitcode.New(exitcode.Usage, &serverError{msg: msg, err: err})
	}

	// A curated command sends a query baked into this binary, so a GraphQL
	// *validation* failure means the CLI and server disagree on the schema —
	// version skew, not a user mistake. Turn the raw 400/envelope into one
	// actionable line (#136). (`hadron api` runs user-authored queries and
	// doesn't go through MapError, so its validation errors surface verbatim.)
	// cli#3732: Apollo's selection cap is a request-size refusal that arrives
	// shaped like a validation failure; say so before the skew check blames the
	// versions. The server's extensions.code is the generic validation one, so it is the message.
	if detail, ok := selectionLimitRefusalMessage(err); ok {
		msg := "the server refused this request as too large (its selection limit, GRAPHQL_MAX_SELECTIONS) — " +
			"this is not a CLI/server version mismatch. Send a smaller request (fewer items per call); " +
			"if a `hadron` command sent it, report the command."
		msg += " (server said: " + detail + ")"
		// The server code rides on the error itself: most commands call MapError,
		// not MapErrorKeepingCode, and the task-command mapper re-maps a plain
		// exitcode error and drops it. A CodedError carrying WithServerCode
		// keeps serverCode in the --json envelope (QA F1). The code is the matching
		// error's own, not the envelope's first (a mixed envelope can lead with
		// another code).
		return &exitcode.CodedError{Code: exitcode.Usage, Err: WithCode(errors.New(msg), "GRAPHQL_VALIDATION_FAILED")}
	}
	// cli#3733: the server's other /graphql admission refusals. Each is a
	// request-size refusal (never skew), told in the CLI's fixed words with the
	// server's sentence after it, exit 2: the caller shortens or splits the request.
	if msg, code, ok := admissionRefusal(err); ok {
		return &exitcode.CodedError{Code: exitcode.Usage, Err: WithCode(errors.New(msg), code)}
	}
	if isSchemaSkew(err) {
		// Direction-neutral: skew can be a stale CLI against a newer server OR a
		// newer CLI against an older self-hosted server — recommending only a CLI
		// upgrade would misdirect the latter.
		msg := "the server rejected a query this `hadron` build sends — the CLI and server schema versions are out of sync. " +
			"Update whichever is behind: upgrade the CLI (`hadron upgrade` shows how), or the server if it is self-hosted. " +
			"`hadron version` shows the CLI build."
		if detail := firstGraphQLMessage(err); detail != "" {
			msg += " (server said: " + detail + ")"
		}
		return exitcode.Newf(exitcode.Usage, "%s", msg)
	}

	// cli#898: an internal fault is the server ANSWERING, with the one generic
	// code and a request id. Keyed on the code alone and checked before the
	// transport class, so a 500 carrying the envelope is exit 1, not 7.
	if id, ok := classifyInternalFault(err); ok {
		return NewInternalFaultError(id, err)
	}

	// #394: a request that never got an answer is not a refusal. Classified
	// before the status switch, because it is the ONLY class that is safe to
	// retry blind — and, after a write, the only one whose outcome is unknown.
	// Curated commands don't tell MapError whether they sent a mutation, so
	// the write caveat is stated conditionally rather than omitted; `hadron
	// api` knows and says it definitely (see RawGraphQL).
	if isCancelled(err) {
		return cancelledError(err) // cli#3708
	}
	if f, ok := classifyTransport(err); ok {
		// The cause stays on the chain (cli#3696); the text is unchanged.
		return exitcode.New(exitcode.Unavailable, &serverError{
			msg: fmt.Sprintf("%s (%s). If this command performs a write, verify the current state before retrying — it may have been applied",
				f.what, f.retryHint),
			err: err,
		})
	}

	// #681: a key whose OAuth grant is `mcp` alone is refused on every
	// non-MCP surface with a generic FORBIDDEN. Left to the extension-code
	// mapping below it would exit 8, whose documented remedy — "ask someone
	// for access" — is false here: the fix is a different credential, which
	// is exactly what 3 means. And the server's sentence names no way out,
	// while the obvious one (`auth token create`) is refused for the same key.
	if kind := OAuthScopeRefusal(err); kind != "" {
		// Apollo's "Context creation failed: " is transport plumbing, not the
		// server's sentence, and it means nothing to the person reading it, so
		// it is dropped the way #566 drops genqlient's decoration. The chain
		// still unwraps to the original error.
		// Per message, before joining (PR #690 review, @copilot): trimming the
		// joined string would strip only the first message's prefix. The list
		// is never empty here, because OAuthScopeRefusal matched an error.
		msgs := ServerMessages(err)
		for i, m := range msgs {
			msgs[i] = strings.TrimPrefix(m, apolloContextFailurePrefix)
		}
		msg := strings.Join(msgs, "; ")
		return exitcode.New(exitcode.AuthRequired, &serverError{msg: msg + " " + ScopeRefusalRemedy(kind), err: err})
	}

	for _, e := range graphQLErrors(err) {
		if extensionCode(e) == "ROLE_GOVERNED" && e.Extensions["kind"] == "comment" {
			return exitcode.New(exitcode.Usage, &serverError{msg: strings.Join(ServerMessages(err), "; ") + " — use `hadron comment` for comment writes", err: err})
		}
		// cli#1268: the server's sentence names its wire arg (agentRef); every
		// CLI caller of a manual run spells that --agent.
		if extensionCode(e) == "RUN_AGENT_REQUIRED" {
			return exitcode.New(exitcode.Usage, &serverError{msg: strings.Join(ServerMessages(err), "; ") + " — pass --agent <ID or URN> (list them with `hadron app agent list <app>`)", err: err})
		}
	}

	var httpErr *graphql.HTTPError
	if errors.As(err, &httpErr) {
		// #563: a non-200 that STILL carries a typed GraphQL envelope is
		// classified by its extensions.code, not by the HTTP status — otherwise
		// a 403/404 (or a 400 that is not schema skew) with a typed code
		// silently downgrades to the generic status mapping on the curated
		// path, while `hadron api`'s raw path already asks the envelope first
		// regardless of status. The status switch is the fallback for a body
		// with no code (a proxy's HTML 404, an unparsed envelope). Schema-skew
		// and transport failures are handled above. A 5xx whose envelope parsed can
		// still reach here (FromNon200Envelope is true for status >= 500).
		for _, e := range graphQLErrors(err) {
			if code := extensionCode(e); code != "" {
				return exitcode.New(codeForExtension(code), cleaned(err))
			}
		}
		switch httpErr.StatusCode {
		case 401:
			return exitcode.New(exitcode.AuthRequired, cleaned(err))
		case 403:
			return exitcode.New(exitcode.Error, cleaned(err))
		case 404:
			return exitcode.New(exitcode.NotFound, cleaned(err))
		}
		return exitcode.New(exitcode.Error, cleaned(err))
	}

	var list gqlerror.List
	if errors.As(err, &list) && len(list) > 0 {
		return exitcode.New(codeForExtension(extensionCode(list[0])), cleaned(err))
	}
	var gqlErr *gqlerror.Error
	if errors.As(err, &gqlErr) {
		return exitcode.New(codeForExtension(extensionCode(gqlErr)), cleaned(err))
	}

	return exitcode.New(exitcode.Error, cleaned(err))
}

// mcpOnlyRefusal is the sentence hadron-server uses to refuse a user key whose
// OAuth grant is `mcp` alone (hadron-server#1270, `authContextAllowsOAuthSurface`),
// on /graphql and on createUserApiKey ("… and cannot create API keys.").
//
// It is matched as CONTAINED, never as a prefix. On /graphql the live message
// is "Context creation failed: This OAuth credential …": Apollo rebuilds the
// context error with that prefix, because graphql's ESM and CJS builds make
// `instanceof GraphQLError` false. #683 matched a prefix and was inert in
// production (#681 reopened). The resolver-level refusal arrives unprefixed.
// Both shapes are pinned in the tests.
//
// The sentence is now only the FALLBACK. Since server#1306 every scope refusal
// carries extensions.reason, which OAuthScopeRefusal reads first; the prose is
// matched only when no reason is sent (a server that predates #1306). Even
// then both halves must match — FORBIDDEN and the sentence — so a stray
// sentence in some other error cannot qualify, and a reworded sentence fails
// safe: the plain FORBIDDEN mapping, with no false remedy.
const mcpOnlyRefusal = "This OAuth credential is limited to the MCP surface"

// apolloContextFailurePrefix is what Apollo 4 prepends to an error thrown from
// the GraphQL context function when it does not recognise it as a GraphQLError.
const apolloContextFailurePrefix = "Context creation failed: "

// MCPOnlyRemedy is appended wherever the CLI meets an MCP-only key. It names
// both ways back, because either may be the one that works: the browser login
// only helps from a CLI that requests `account` (v0.15.0+), and a portal key
// is the one route that needs no CLI upgrade.
const MCPOnlyRemedy = "This key was issued for MCP clients only, and the CLI needs one with the `account` scope. " +
	"Sign in again with `hadron auth logout && hadron auth login` (hadron v0.15.0 or later requests `account`), " +
	"or create a key on the portal's API keys page (/app/account/api-keys) and run `hadron auth login --with-token` with it. " +
	"If the key comes from HADRON_TOKEN, replace that variable instead."

// UnsupportedScopeRemedy is appended for a key whose OAuth grant carries a
// scope this server does not support: it is refused everywhere, so the only
// fix is a new credential (server#1306).
const UnsupportedScopeRemedy = "Sign in again with `hadron auth logout && hadron auth login`, " +
	"or create a key on the portal's API keys page (/app/account/api-keys) and run `hadron auth login --with-token` with it. " +
	"If the key comes from HADRON_TOKEN, replace that variable instead."

// ScopeRefusal names why the server refused a credential by its OAuth scope.
// Its values are also `auth token validate`'s rejectedReason.
type ScopeRefusal string

const (
	// ScopeMCPOnly: the grant is `mcp` alone, valid for MCP clients only.
	ScopeMCPOnly ScopeRefusal = "mcp-only-scope"
	// ScopeUnsupported: the grant carries a scope this server does not
	// support, so it is refused everywhere.
	ScopeUnsupported ScopeRefusal = "unsupported-scope"
)

// Server reasons for a scope refusal (server#1306, extensions.reason).
const (
	reasonScopeInsufficient = "OAUTH_SCOPE_INSUFFICIENT"
	reasonScopeUnsupported  = "OAUTH_SCOPE_UNSUPPORTED"
)

// OAuthScopeRefusal classifies a FORBIDDEN that refuses the CREDENTIAL, not
// the caller's permission. extensions.reason decides whenever the server sends
// it (server#1306), and an unknown reason is NOT a scope refusal. Only a
// server that sends no reason at all (one that predates #1306) is recognised
// by the MCP-only sentence, so the CLI works in either deploy order. Anything else returns "",
// and the error keeps its ordinary FORBIDDEN mapping. Call it on the RAW error.
func OAuthScopeRefusal(err error) ScopeRefusal {
	for _, e := range graphQLErrors(err) {
		if e == nil || extensionCode(e) != "FORBIDDEN" {
			continue
		}
		if raw, present := e.Extensions["reason"]; present {
			// A server that sends reason has decided: an UNKNOWN reason is not
			// a scope refusal this CLI understands, whatever the prose says
			// (#698 review, Codex and Copilot).
			reason, _ := raw.(string)
			switch reason {
			case reasonScopeInsufficient:
				return ScopeMCPOnly
			case reasonScopeUnsupported:
				return ScopeUnsupported
			}
			continue
		}
		// No reason at all: a server that predates server#1306.
		if strings.Contains(e.Message, mcpOnlyRefusal) {
			return ScopeMCPOnly
		}
	}
	return ""
}

// ScopeRefusalRemedy is the recovery the CLI appends for a scope refusal.
func ScopeRefusalRemedy(kind ScopeRefusal) string {
	if kind == ScopeUnsupported {
		return UnsupportedScopeRemedy
	}
	return MCPOnlyRemedy
}

// IsMCPOnlyCredential reports whether err is the server refusing an MCP-only
// key (#681). Call it on the RAW error, before MapError wraps it.
func IsMCPOnlyCredential(err error) bool {
	return OAuthScopeRefusal(err) == ScopeMCPOnly
}

// HasErrorCode reports whether err carries a GraphQL error whose
// extensions.code equals code, including a non-200 HTTPError with a parsed
// GraphQL response. It also follows MapError's wrapping, though callers that
// need a special recovery path should branch before mapping the error — e.g.
// a guarded spec edit keeping its proposal on NODE_WRITE_CONFLICT.
func HasErrorCode(err error, code string) bool {
	for _, e := range graphQLErrors(err) {
		if extensionCode(e) == code {
			return true
		}
	}
	return false
}

// OnlyErrorCodes reports whether err carries at least one GraphQL error and
// EVERY one has an extensions.code in codes. A list that mixes a known
// refusal with any other failure is false: callers that downgrade a refusal
// to a soft result must not swallow an internal error riding beside it.
func OnlyErrorCodes(err error, codes ...string) bool {
	list := graphQLErrors(err)
	if len(list) == 0 || FromNon200Envelope(err) {
		return false
	}
	for _, e := range list {
		known := false
		for _, c := range codes {
			if extensionCode(e) == c {
				known = true
				break
			}
		}
		if !known {
			return false
		}
	}
	return true
}

// OnlyErrorCodesAtRoot is OnlyErrorCodes that also requires every error to sit at
// the operation's own level: no path, or a path of one segment (the mutation
// field itself). An error beneath it (path [revokeGrant, state]) is a result field
// failing AFTER the write may have committed, so it is never a proof that nothing
// happened, whatever its code.
func OnlyErrorCodesAtRoot(err error, codes ...string) bool {
	if !OnlyErrorCodes(err, codes...) {
		return false
	}
	for _, e := range graphQLErrors(err) {
		if e != nil && len(e.Path) > 1 {
			return false
		}
	}
	return true
}

// OnlyErrorCodesAtField is OnlyErrorCodes that also requires every error's path to START at the named top-level
// field. A request that reads two fields (hadron-cli#3372 G2: sessionBootPrompt and worker(ref:)) can fail in
// either, and a code is only that field's answer when its own path says so; an error with no path, or one
// that starts elsewhere, is false.
func OnlyErrorCodesAtField(err error, field string, codes ...string) bool {
	if !OnlyErrorCodes(err, codes...) {
		return false
	}
	for _, e := range graphQLErrors(err) {
		if e == nil || len(e.Path) == 0 || e.Path[0] != ast.PathName(field) {
			return false
		}
	}
	return true
}

// ErrorCodeExtension reads a named string extension off the GraphQL error
// carrying code — the typed-error contract: a client reads extensions,
// never the message text. ok is false when no error carries the code, or
// the extension is absent or not a string.
func ErrorCodeExtension(err error, code, key string) (string, bool) {
	for _, e := range graphQLErrors(err) {
		if extensionCode(e) != code {
			continue
		}
		if v, ok := e.Extensions[key].(string); ok {
			return v, true
		}
	}
	return "", false
}

// FromNon200Envelope reports whether err is a GraphQL error envelope that
// arrived inside a non-200 HTTP response of status 5xx. graphQLErrors reads
// that envelope exactly as it reads a 200 one, but a 5xx is not proof the
// operation was refused: a gateway can answer 502/504 with a JSON body that
// carries an `errors` list, after the server committed the write (cli#1495).
// A caller deciding "was this refused, definitely?" must exclude it.
func FromNon200Envelope(err error) bool {
	var httpErr *graphql.HTTPError
	return errors.As(err, &httpErr) && httpErr.StatusCode >= 500
}

// ServerCodeOf returns the first non-empty extensions.code of err's GraphQL
// errors, or "" when it carries none. Call it on the RAW error.
func ServerCodeOf(err error) string {
	for _, e := range graphQLErrors(err) {
		if code := extensionCode(e); code != "" {
			return code
		}
	}
	return ""
}

// serverCodeError carries the server's code to the --json error envelope (the
// root handler reads it through ServerCode), so a script can tell FORBIDDEN
// from UNAUTHENTICATED behind the same exit code. The message is the mapped
// error's, untouched.
type serverCodeError struct {
	error
	code string
}

func (e *serverCodeError) Unwrap() error      { return e.error }
func (e *serverCodeError) ServerCode() string { return e.code }

// outputGuardError carries a predicate that says whether a candidate output
// string would carry text the error's producer proved it had removed (a
// redacted secret). It exists for post-redaction text assembly: whatever a
// later layer appends to the message must pass the same containment test the
// message itself passed (cli#2761).
type outputGuardError struct {
	error
	carries func(string) bool
}

func (e *outputGuardError) Unwrap() error { return e.error }

// WithOutputGuard attaches carries to err. A nil err or nil carries returns err
// unchanged. Error() and Unwrap() are err's, untouched.
func WithOutputGuard(err error, carries func(string) bool) error {
	if err == nil || carries == nil {
		return err
	}
	return &outputGuardError{error: err, carries: carries}
}

// OutputCarriesGuarded reports whether err carries an output guard that
// rejects candidate. An error with no guard rejects nothing.
func OutputCarriesGuarded(err error, candidate string) bool {
	var g *outputGuardError
	return errors.As(err, &g) && g.carries(candidate)
}

// WithServerCode keeps the server's extensions.code of raw on mapped, for the
// --json envelope's serverCode. A nil mapped stays nil whatever raw carries;
// without a code mapped is returned as it was. Only mapped is wrapped, so
// neither Error() nor Unwrap() exposes raw.
func WithServerCode(mapped, raw error) error {
	if mapped == nil {
		return nil
	}
	// A mapper that already chose the code (the selection-limit branch picks the
	// matching error's, not the envelope's first) keeps it.
	var already interface{ ServerCode() string }
	if errors.As(mapped, &already) && already.ServerCode() != "" {
		return mapped
	}
	if code := ServerCodeOf(raw); code != "" {
		return &serverCodeError{error: mapped, code: code}
	}
	return mapped
}

// WithCode carries a server code that arrived as DATA rather than as a GraphQL
// error (a claim result's refusalCode, cli#1524) on mapped, for the --json
// envelope's serverCode, exactly as WithServerCode does for a thrown one. A nil
// mapped stays nil; an empty code returns mapped as it was.
func WithCode(mapped error, code string) error {
	if mapped == nil || code == "" {
		return mapped
	}
	return &serverCodeError{error: mapped, code: code}
}

// MapErrorKeepingCode is MapError that also keeps the server's extensions.code
// on the result, for the --json envelope's serverCode.
func MapErrorKeepingCode(err error) error {
	return WithServerCode(MapError(err), err)
}

// graphQLErrors extracts the GraphQL error list from any of the shapes an
// operation can fail as: a bare list, a single error, or a non-200 HTTPError
// whose parsed body carries them.
func graphQLErrors(err error) gqlerror.List {
	var list gqlerror.List
	if errors.As(err, &list) {
		return list
	}
	var gqlErr *gqlerror.Error
	if errors.As(err, &gqlErr) {
		return gqlerror.List{gqlErr}
	}
	var httpErr *graphql.HTTPError
	if errors.As(err, &httpErr) {
		return httpErr.Response.Errors
	}
	return nil
}

// IsGraphQLValidationFor reports a schema-validation refusal naming one
// field or argument. It reads the parsed GraphQL envelope, including the one
// inside an HTTPError, rather than matching HTTPError.Error's JSON-escaped
// rendering. Callers use it only when retrying a compatible operation is safe.
func IsGraphQLValidationFor(err error, name string) bool {
	for _, e := range graphQLErrors(err) {
		if isValidationErrorFor(e, name) {
			return true
		}
	}
	return false
}

// IsGraphQLValidationOnlyFor reports whether err is a GraphQL error envelope
// in which EVERY error is a validation rejection of one of names — an older
// server that lacks exactly those fields and nothing else wrong. It is the
// predicate for tolerating that absence: IsGraphQLValidationFor answers "is
// one of the errors this?", so a mixed envelope (an unknown new field plus a
// FORBIDDEN) would be swallowed with it (cli#1529 LOCAL P2). An envelope with
// no parsed errors is not tolerated.
func IsGraphQLValidationOnlyFor(err error, names ...string) bool {
	list := graphQLErrors(err)
	if len(list) == 0 {
		return false
	}
	for _, e := range list {
		matched := false
		for _, name := range names {
			if isValidationErrorFor(e, name) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// IsFrameworkValidationOnlyFor reports whether every error in err's envelope is
// the framework's own rejection of a selected field, and the rejected field is
// one of names: extensions.code GRAPHQL_VALIDATION_FAILED and a message of the
// form `Cannot query field "<name>" on type "…"`. The name is read from the
// rejected-field position only, never from anywhere in the text: the validator's
// own suggestion (`Did you mean "agentUrn"?`) or type name would otherwise
// misread an unrelated rejection as this one (cli#1957 LOCAL P2). It also
// requires the code, because genqlient turns a non-JSON non-200 body into one
// code-less error whose message is the raw text (cli#1955). Use it where the
// sentence printed claims the server itself rejected that field.
func IsFrameworkValidationOnlyFor(err error, names ...string) bool {
	list := graphQLErrors(err)
	if len(list) == 0 {
		return false
	}
	for _, e := range list {
		if e == nil || extensionCode(e) != "GRAPHQL_VALIDATION_FAILED" {
			return false
		}
		m := rejectedFieldRE.FindStringSubmatch(e.Message)
		if m == nil || !slices.Contains(names, m[1]) {
			return false
		}
	}
	return true
}

// IsFrameworkValidationRejectingSuccessor reports whether err is the framework
// rejecting a document that selects a mutation field newer than the server: an
// envelope in which EVERY error is a GRAPHQL_VALIDATION_FAILED refusal, each one
// either of a selected field in fields (read from the rejected-field position)
// or `Unknown type "<T>"` for a T in types, and at least one of them rejects
// requireField itself. Validation is the whole document's, before anything
// runs, so a server that lacks the new field usually lacks the newer sub-fields
// and types the same document selects too (an older server answers all of them
// in one envelope): such an envelope is one refusal, not a mix. An error of any
// other kind, or a rejection of a name not listed, is not this (cli#3645). An
// envelope that arrived in a 5xx is not it either: a gateway can answer 502/504
// with an errors body after the server committed the write, and the caller's
// next step is a second write (FromNon200Envelope, cli#1495, cli#3659).
func IsFrameworkValidationRejectingSuccessor(err error, requireField string, fields, types []string) bool {
	list := graphQLErrors(err)
	if len(list) == 0 || FromNon200Envelope(err) {
		return false
	}
	sawRequired := false
	for _, e := range list {
		// A validation refusal happens before execution and names no path; an
		// error with a path came from a resolver that ran, possibly after a write
		// (local F1 at 67f0cce1).
		if e == nil || len(e.Path) > 0 || extensionCode(e) != "GRAPHQL_VALIDATION_FAILED" {
			return false
		}
		if m := rejectedFieldRE.FindStringSubmatch(e.Message); m != nil {
			if m[1] == requireField {
				sawRequired = true
			} else if !slices.Contains(fields, m[1]) {
				return false
			}
			continue
		}
		if m := unknownTypeRE.FindStringSubmatch(e.Message); m != nil && slices.Contains(types, m[1]) {
			continue
		}
		return false
	}
	return sawRequired
}

var unknownTypeRE = regexp.MustCompile(`^Unknown type "([^"]+)"`)

// rejectedFieldRE reads the field a validation error rejects: the first quoted
// token of `Cannot query field "<field>" on type "<type>"`.
var rejectedFieldRE = regexp.MustCompile(`^Cannot query field "([^"]+)" on type "`)

// isValidationErrorFor is one error's half of IsGraphQLValidationFor.
func isValidationErrorFor(e *gqlerror.Error, name string) bool {
	if e == nil || !strings.Contains(e.Message, `"`+name+`"`) {
		return false
	}
	code := extensionCode(e)
	if code != "" && code != "GRAPHQL_VALIDATION_FAILED" {
		return false
	}
	return code == "GRAPHQL_VALIDATION_FAILED" ||
		strings.Contains(e.Message, "Cannot query field") ||
		strings.Contains(e.Message, "Unknown field") ||
		strings.Contains(e.Message, "Unknown argument")
}

// IsUnknownInputFieldOnly reports whether err is a GraphQL envelope in which
// EVERY error is the server's variable-coercion refusal of one of fields as
// not defined by the input type — an older server that lacks exactly those
// input fields (`Field "<f>" is not defined by type "<inputType>"`). It is a
// pre-execution refusal, so nothing was stored and a resend is safe. An error
// with a path (it came from a resolver, possibly after a write), any other code
// than BAD_USER_INPUT / GRAPHQL_VALIDATION_FAILED, any other message, transport
// failures and a mixed envelope are all NOT this (cli#2063).
func IsUnknownInputFieldOnly(err error, inputType string, fields ...string) bool {
	list := graphQLErrors(err)
	if len(list) == 0 {
		return false
	}
	for _, e := range list {
		if e == nil || len(e.Path) > 0 {
			return false
		}
		if c := extensionCode(e); c != "" && c != "BAD_USER_INPUT" && c != "GRAPHQL_VALIDATION_FAILED" {
			return false
		}
		matched := false
		for _, f := range fields {
			if strings.Contains(e.Message, `Field "`+f+`" is not defined by type "`+inputType+`"`) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// concealedVariableInputMessage is the fixed text hadron-server's
// formatGraphQLError (#2087/#2091) puts on EVERY execution-time variable-coercion
// failure. The concealment is deliberate and the server names no field, so a
// compat path cannot key on an input field's name for an input that travels in a
// variable (hadron-cli#3352).
const concealedVariableInputMessage = "Invalid GraphQL variable input."

// IsConcealedVariableInput reports whether err is a GraphQL envelope in which
// EVERY error is the server's concealed variable-coercion answer: the fixed
// message, extensions.code BAD_USER_INPUT, and no path. Coercion runs before any
// resolver, so nothing was written. It says only that an INPUT was refused, never
// which field: callers use it where the operation's only skew-prone part is a
// known optional input field, and must not claim a field it cannot see. Transport
// failures, an error with a path, another code or message, and a mixed envelope
// are not this.
func IsConcealedVariableInput(err error) bool {
	list := graphQLErrors(err)
	if len(list) == 0 {
		return false
	}
	for _, e := range list {
		if e == nil || len(e.Path) > 0 || extensionCode(e) != "BAD_USER_INPUT" ||
			strings.TrimSpace(e.Message) != concealedVariableInputMessage {
			return false
		}
	}
	return true
}

// IsDefiniteRefusal reports whether err is the server ANSWERING with a coded
// refusal of the operation: a non-empty GraphQL error list in which every error
// carries a code other than INTERNAL_SERVER_ERROR. Only then is it safe to say
// the operation did not take effect. A transport failure, a timeout, a
// malformed answer or an internal error can follow a commit, so they are an
// unknown outcome, not a refusal (cli#2108).
func IsDefiniteRefusal(err error) bool {
	list := graphQLErrors(err)
	if len(list) == 0 {
		return false
	}
	for _, e := range list {
		c := extensionCode(e)
		if e == nil || c == "" || c == "INTERNAL_SERVER_ERROR" {
			return false
		}
	}
	return true
}

// IsDefiniteRefusalAt is IsDefiniteRefusal narrowed to the refusal of ONE
// mutation field: every error must be coded AND carry either no path (it was
// refused before the resolver ran) or exactly [field] (the resolver itself
// refused). An error below the field (path [field, "revision"], ...) came from
// resolving the RETURNED object, which happens after the write committed, so
// the outcome is unknown, however well coded it is (cli#398).
func IsDefiniteRefusalAt(err error, field string) bool {
	if !IsDefiniteRefusal(err) {
		return false
	}
	for _, e := range graphQLErrors(err) {
		if len(e.Path) == 0 {
			continue
		}
		if len(e.Path) != 1 || e.Path[0] != ast.PathName(field) {
			return false
		}
	}
	return true
}

// IsSchemaSkew reports whether err is the server rejecting a query this build
// sends (a GraphQL validation failure) — the server lacks an operation or
// field. A command that needs a more specific sentence than MapError's generic
// skew hint (and a different exit code) asks this before mapping.
func IsSchemaSkew(err error) bool { return isSchemaSkew(err) }

// isSchemaSkew reports whether err is a GraphQL validation failure — the server
// rejecting a query that references a field/operation it doesn't have.
func isSchemaSkew(err error) bool {
	// cli#3603: a 5xx is never schema skew. A gateway or a crashing server can
	// answer with a validation-shaped envelope, and blaming the CLI/server
	// versions for that misleads; mapError reports it as a server failure.
	return !FromNon200Envelope(err) && validationShaped(err) && !isSelectionLimitRefusal(err)
}

// tokenCapPrefixes and tokenCapSuffix are graphql-js's maxTokens message
// fragments (Apollo parseOptions.maxTokens, hadron-server GRAPHQL_MAX_TOKENS).
// graphql-js 16.13.1 spells it "more that N tokens" (a typo in its parser),
// found by QA against a real server; "more than" is accepted too, so an
// upstream typo fix does not break the match. The token cap has no code of its
// own, only GRAPHQL_PARSE_FAILED like any syntax error, so the text tells it
// apart; any other rewording sends that leg back to the server's own message
// (exit 1). The pins hold the spelling copied from the real server.
var tokenCapPrefixes = []string{"Document contains more that ", "Document contains more than "}

const tokenCapSuffix = "tokens"

func isTokenCapMessage(msg string) bool {
	for _, p := range tokenCapPrefixes {
		if i := strings.Index(msg, p); i >= 0 && strings.Contains(msg[i+len(p):], tokenCapSuffix) {
			return true
		}
	}
	return false
}

// admissionRefusal recognises the query-bytes (QUERY_TOO_LARGE), depth/cost
// (QUERY_TOO_COMPLEX) and token-cap (GRAPHQL_PARSE_FAILED + text) refusals on a
// non-5xx answer (a 5xx stays a server failure, cli#3603) and returns the
// sentence to show and the matching error's own server code (cli#3733).
func admissionRefusal(err error) (msg, code string, ok bool) {
	if FromNon200Envelope(err) {
		return "", "", false
	}
	const tail = " — this is not a CLI/server version mismatch"
	for _, e := range graphQLErrors(err) {
		if e == nil {
			continue
		}
		limit, _ := e.Extensions["limit"].(string)
		var max string
		switch v := e.Extensions["max"].(type) {
		case float64:
			max = strconv.FormatFloat(v, 'f', -1, 64)
		case string:
			max = v
		}
		switch extensionCode(e) {
		case "QUERY_TOO_LARGE":
			what := "QUERY_TOO_LARGE"
			if limit == "bytes" && max != "" {
				what = "query size limit " + max + " bytes, QUERY_TOO_LARGE"
			}
			msg = "the server refused this request as too large (" + what + ")" + tail +
				". Send a smaller request; if a `hadron` command sent it, report the command."
		case "QUERY_TOO_COMPLEX":
			what := "QUERY_TOO_COMPLEX"
			if limit != "" && max != "" {
				what = "its " + limit + " limit, max " + max + ", QUERY_TOO_COMPLEX"
			}
			msg = "the server refused this request as too complex (" + what + ")" + tail +
				". Split it into smaller requests; if a `hadron` command sent it, report the command."
		case "GRAPHQL_PARSE_FAILED":
			if !isTokenCapMessage(e.Message) {
				continue
			}
			msg = "the server refused this request as too long (its token limit, GRAPHQL_PARSE_FAILED)" + tail +
				" or a syntax error. Send a smaller request; if a `hadron` command sent it, report the command."
		default:
			continue
		}
		return msg + " (server said: " + e.Message + ")", extensionCode(e), true
	}
	return "", "", false
}

// selectionLimitText is Apollo's maxRecursiveSelections message fragment
// (hadron-server src/composition/server.ts, GRAPHQL_MAX_SELECTIONS). Pinned
// verbatim in errors_selection_limit_3732_test.go.
const selectionLimitText = "recursively requests too many selections"

// selectionLimitRefusalMessage reports whether err is the server's selection-cap
// refusal: a non-5xx GRAPHQL_VALIDATION_FAILED whose message carries
// selectionLimitText (cli#3732). It returns that matching error's own message,
// not the envelope's first, so the "server said" quote is the right one. A 5xx
// stays a server failure (cli#3603).
func selectionLimitRefusalMessage(err error) (string, bool) {
	if FromNon200Envelope(err) {
		return "", false
	}
	for _, e := range graphQLErrors(err) {
		if e != nil && extensionCode(e) == "GRAPHQL_VALIDATION_FAILED" && strings.Contains(e.Message, selectionLimitText) {
			return e.Message, true
		}
	}
	return "", false
}

func isSelectionLimitRefusal(err error) bool {
	_, ok := selectionLimitRefusalMessage(err)
	return ok
}

// validationShaped reports whether err carries the GRAPHQL_VALIDATION_FAILED
// code or a "Cannot query field" message, at any HTTP status. Skew is this
// shape on a non-5xx answer (isSchemaSkew).
func validationShaped(err error) bool {
	for _, e := range graphQLErrors(err) {
		if e != nil && (extensionCode(e) == "GRAPHQL_VALIDATION_FAILED" || strings.Contains(e.Message, "Cannot query field")) {
			return true
		}
	}
	// Fallback for a 400 whose body genqlient didn't parse into Response.Errors.
	var httpErr *graphql.HTTPError
	if errors.As(err, &httpErr) && httpErr.StatusCode == 400 {
		s := err.Error()
		return strings.Contains(s, "GRAPHQL_VALIDATION_FAILED") || strings.Contains(s, "Cannot query field")
	}
	return false
}

// firstGraphQLMessage returns a concise server-side message for the skew hint,
// preferring the structured error, else the first "message" in the raw body.
func firstGraphQLMessage(err error) string {
	for _, e := range graphQLErrors(err) {
		if e != nil && e.Message != "" {
			return e.Message
		}
	}
	// Fallback: pull the first "message" from a raw JSON body, honoring
	// backslash escapes so an embedded \" (e.g. Cannot query field \"x\") ends
	// the value at the real closing quote instead of truncating at the first \".
	s := err.Error()
	const key = `"message":"`
	i := strings.Index(s, key)
	if i < 0 {
		return ""
	}
	rest := s[i+len(key):]
	var b strings.Builder
	for j := 0; j < len(rest); j++ {
		switch c := rest[j]; {
		case c == '\\' && j+1 < len(rest):
			j++
			b.WriteByte(rest[j]) // emit the escaped char literally
		case c == '"':
			return b.String() // unescaped closing quote
		default:
			b.WriteByte(c)
		}
	}
	return ""
}

func extensionCode(e *gqlerror.Error) string {
	if e == nil || e.Extensions == nil {
		return ""
	}
	if code, ok := e.Extensions["code"].(string); ok {
		return code
	}
	return ""
}

// TakenDetail is the informed-takeover payload a WORKER_TAKEN error carries
// (hadron-server#940): everything the takeover prompt needs, in one round
// trip. Fields are empty when the server omitted them (lastDriver is null
// for an unattributed session).
type TakenDetail struct {
	WorkerID   string
	SessionID  string
	LastDriver string
	LastSeenAt string
}

// WorkerTakenDetail extracts the WORKER_TAKEN payload from err's
// extensions; ok is false when err is not that error. The MESSAGE also
// narrates the payload today, but the extensions are the documented
// contract (cor:agt:020:03) — render from these, not from message wording.
// Call it BEFORE MapError wraps the error.
func WorkerTakenDetail(err error) (TakenDetail, bool) {
	for _, e := range graphQLErrors(err) {
		if e == nil || extensionCode(e) != "WORKER_TAKEN" {
			continue
		}
		d := TakenDetail{}
		if e.Extensions != nil {
			d.WorkerID, _ = e.Extensions["workerId"].(string)
			d.SessionID, _ = e.Extensions["sessionId"].(string)
			d.LastDriver, _ = e.Extensions["lastDriver"].(string)
			d.LastSeenAt, _ = e.Extensions["lastSeenAt"].(string)
		}
		return d, true
	}
	return TakenDetail{}, false
}

// HeldDetail is the payload a WORKER_HELD error carries
// (hadron-server#1050): whose name it is, and since when.
//
// TWO server paths raise this code and they do NOT carry the same fields.
// The pre-transaction check resolves the holder and sends workerId, heldBy,
// heldByName and heldAt; the compare-and-set inside the session-creating
// transaction — the one that refuses the loser of a race — sends only
// workerId and heldBy, because it has no holder read to spare. So HolderName
// and HeldAt are absent on a perfectly ordinary refusal, and a caller that
// renders them unconditionally prints a half-empty sentence on the path a
// concurrent bind takes. Every field is best-effort; only ok is a promise.
type HeldDetail struct {
	WorkerID   string
	HolderID   string
	HolderName string
	HeldAt     string
}

// WorkerHeldDetail extracts the WORKER_HELD payload from err's extensions;
// ok is false when err is not that error. Rendered from the extensions, not
// the message wording (cor:agt:020:09 is the contract). Call it BEFORE
// MapError wraps the error.
//
// HELD is not TAKEN and the difference is the whole point: a held name is
// somebody's until they release it, so this refusal has no --force. Never
// pair it with a takeover suggestion.
func WorkerHeldDetail(err error) (HeldDetail, bool) {
	for _, e := range graphQLErrors(err) {
		if e == nil || extensionCode(e) != "WORKER_HELD" {
			continue
		}
		d := HeldDetail{}
		if e.Extensions != nil {
			d.WorkerID, _ = e.Extensions["workerId"].(string)
			d.HolderID, _ = e.Extensions["heldBy"].(string)
			d.HolderName, _ = e.Extensions["heldByName"].(string)
			d.HeldAt, _ = e.Extensions["heldAt"].(string)
		}
		return d, true
	}
	return HeldDetail{}, false
}

// ResumeMismatch is the payload of a RESUME_REFUSED with reason
// WORKER_MISMATCH (hadron-server#3822, cli#1839): the caller named the worker
// it expected to recover, and nothing of that worker's waits while a claim or
// live session of another worker of the caller's does. Every field is
// best-effort: the expected worker's name is null unless the caller may read it.
type ResumeMismatch struct {
	Picked             bool
	ExpectedWorkerID   string
	ExpectedWorkerName string
	FoundWorkerID      string
	FoundWorkerName    string
	// FoundSource is CLAIM or LIVE_SESSION.
	FoundSource string
}

// ResumeWorkerMismatch extracts the WORKER_MISMATCH payload from err's
// extensions; ok is false for any other error, including the other
// RESUME_REFUSED reasons. Call it BEFORE MapError wraps the error.
func ResumeWorkerMismatch(err error) (ResumeMismatch, bool) {
	for _, e := range graphQLErrors(err) {
		if e == nil || extensionCode(e) != "RESUME_REFUSED" {
			continue
		}
		if reason, _ := e.Extensions["reason"].(string); reason != "WORKER_MISMATCH" {
			continue
		}
		d := ResumeMismatch{}
		d.Picked, _ = e.Extensions["picked"].(bool)
		d.ExpectedWorkerID, _ = e.Extensions["expectedWorkerId"].(string)
		d.ExpectedWorkerName, _ = e.Extensions["expectedWorkerName"].(string)
		d.FoundWorkerID, _ = e.Extensions["foundWorkerId"].(string)
		d.FoundWorkerName, _ = e.Extensions["foundWorkerName"].(string)
		d.FoundSource, _ = e.Extensions["foundSource"].(string)
		return d, true
	}
	return ResumeMismatch{}, false
}

// ResumeMismatchDetails is the --json envelope's `extensions` for a
// WORKER_MISMATCH refusal: the code, the reason and exactly the fields the
// server sent, never invented ones. Nil for any other error.
func ResumeMismatchDetails(err error) map[string]any {
	for _, e := range graphQLErrors(err) {
		if e == nil || extensionCode(e) != "RESUME_REFUSED" {
			continue
		}
		if reason, _ := e.Extensions["reason"].(string); reason != "WORKER_MISMATCH" {
			continue
		}
		details := map[string]any{"code": "RESUME_REFUSED", "reason": "WORKER_MISMATCH"}
		for _, key := range []string{"picked", "expectedWorkerId", "expectedWorkerName", "foundWorkerId", "foundWorkerName", "foundSource"} {
			v, present := e.Extensions[key]
			switch v.(type) {
			case string, bool:
				details[key] = v
			case nil:
				// Sent as null (expectedWorkerName is null unless the caller
				// may read that worker): kept, so the envelope shows what the
				// server sent rather than only its non-null part.
				if present {
					details[key] = nil
				}
			}
		}
		return details
	}
	return nil
}

// EndRefusedBeforeCommit reports whether an endSession failure PROVABLY changed
// nothing — the only case in which a client may tell its caller that a handoff
// was definitely not recorded.
//
// It is deliberately ONE code, and not a taxonomy. `cor:agt:020:10` guarantees
// that a failed handoff write REFUSES the end, so `HANDOFF_WRITE_FAILED` is a
// SPEC-BACKED statement that nothing committed. Every other outcome is treated
// as unknown, including other GraphQL errors, because there is no way from here
// to tell a pre-commit refusal from a post-commit one:
//
//   - GraphQL returns `data` AND `errors` when a nested resolver fails after
//     the mutation ran, and
//   - null-bubbling from a non-null child NULLS `data.endSession` even though
//     the write happened,
//
// so neither the presence of an error nor the absence of a payload proves a
// refusal (PR #528 review, Codex, twice).
//
// The asymmetry is the whole design. Saying "may not have been recorded" when
// it definitely was not is harmless — the remedy is identical, since one stint
// records one handoff. Saying "was NOT recorded" when it WAS is the worst
// sentence this command can print, and it would make a later retry failure look
// like confirmation of data loss. So the definite wording is earned by a
// guarantee, not inferred from a shape.
//
// Call it BEFORE MapError wraps.
func EndRefusedBeforeCommit(err error) bool {
	list := graphQLErrors(err)
	if len(list) == 0 {
		return false // transport failure: the outcome is unknowable from here
	}
	for _, e := range list {
		if e == nil || extensionCode(e) != "HANDOFF_WRITE_FAILED" {
			return false // anything unrecognized keeps the whole answer ambiguous
		}
	}
	return true
}

// HoldStaleDetail is the payload a WORKER_HOLD_STALE error carries
// (hadron-server#1084): the hold found NOW, at the moment the guarded write
// refused the caller's assertion.
//
// HolderID is EMPTY when the name is currently held by NOBODY — the server
// sends `heldByUserId: null` for that, and it is a real answer rather than a
// missing field: it is what a caller who asserted a specific holder gets when
// the name was released underneath them. `Held` reports which of the two it is,
// because "" alone cannot: a JSON null and an absent key both decode to "".
//
// The server deliberately does NOT say whose hold it is relative to the caller,
// nor whether releasing would be a force-release. It throws before comparing
// the holder to the caller, and the account now holding the name may well BE
// the caller — a caller asserting expectUnheld who turns out to hold it
// themselves is the plain case. The client knows its own id and can decide;
// rendering the server's neutrality as an accusation is the mistake this
// comment exists to prevent.
type HoldStaleDetail struct {
	WorkerID string
	HolderID string
	Held     bool
}

// WorkerHoldStaleDetail extracts the WORKER_HOLD_STALE payload from err's
// extensions; ok is false when err is not that error. Call it BEFORE MapError
// wraps the error, like WorkerHeldDetail.
func WorkerHoldStaleDetail(err error) (HoldStaleDetail, bool) {
	for _, e := range graphQLErrors(err) {
		if e == nil || extensionCode(e) != "WORKER_HOLD_STALE" {
			continue
		}
		d := HoldStaleDetail{}
		d.WorkerID, _ = e.Extensions["workerId"].(string)
		// PRESENCE first, then type (PR #524 review, Copilot). A bare type
		// assertion cannot tell `heldByUserId: null` from an ABSENT key — both
		// fail it — and the two mean opposite things here: null is a definite
		// "held by nobody now", which sends the caller down the
		// nothing-left-to-release path, while absent means the payload cannot
		// be interpreted at all.
		//
		// So an uninterpretable payload returns ok=false rather than a
		// confident Held=false, and the caller falls through to ordinary error
		// handling — where MapError turns the code into a Conflict carrying the
		// server's own message. Refusing to read a payload is always available;
		// guessing at one is what produces a claim nobody can back.
		raw, present := e.Extensions["heldByUserId"]
		if !present {
			return HoldStaleDetail{}, false
		}
		switch v := raw.(type) {
		case nil:
			// Explicit null — the name is held by nobody now.
		case string:
			d.HolderID, d.Held = v, v != ""
		default:
			return HoldStaleDetail{}, false
		}
		return d, true
	}
	return HoldStaleDetail{}, false
}

// Holder names the person holding the name, preferring the handle the server
// resolved and falling back to the raw user id — which is what the race path
// leaves us with. Empty only when the server sent neither.
func (d HeldDetail) Holder() string {
	if d.HolderName != "" {
		return d.HolderName
	}
	return d.HolderID
}

// DescendantCount returns the descendant count carried by a
// NODE_HAS_DESCENDANTS error (server #661: its extensions.count), or -1 when err
// is not that error or carries no non-negative numeric count. JSON numbers decode
// to float64, but a few other numeric shapes are tolerated. A negative or
// non-numeric value is treated as "no count" (-1) so callers never render a
// nonsensical "-N descendant(s)". Call it BEFORE MapError wraps the error.
func DescendantCount(err error) int { return ExtensionCount(err, "NODE_HAS_DESCENDANTS") }

// ExtensionCount is DescendantCount for any typed error that carries
// extensions.count — CROSS_MEMORY_EDGES (deleteNode, cli#1341) counts the
// edges linking the node to other memories. -1 when absent or not a count.
func ExtensionCount(err error, code string) int {
	for _, e := range graphQLErrors(err) {
		if e == nil || extensionCode(e) != code || e.Extensions == nil {
			continue
		}
		n := -1
		switch v := e.Extensions["count"].(type) {
		case float64:
			n = int(v)
		case int:
			n = v
		case int64:
			n = int(v)
		case json.Number:
			if i, cerr := v.Int64(); cerr == nil {
				n = int(i)
			}
		}
		if n >= 0 {
			return n
		}
		return -1
	}
	return -1
}

func codeForExtension(code string) int {
	switch {
	// Content-validation reports (#1706 / server #1332): caller-provided
	// revision/task inputs, server-owned configuration state and identity.
	case code == "CONTENT_VALIDATION_REPORTER_UNKNOWN" || code == "CONTENT_VALIDATION_REPORTER_IS_AUTHOR":
		return exitcode.Forbidden
	case code == "CONTENT_VALIDATION_NODE_REVISION_INVALID" || code == "CONTENT_VALIDATION_TASK_REVISION_INVALID" || code == "CONTENT_VALIDATION_WRONG_TASK":
		return exitcode.Usage
	case code == "CONTENT_VALIDATION_NOT_CONFIGURED" || code == "CONTENT_VALIDATION_TASK_BROKEN" || code == "CONTENT_VALIDATION_RUN_ID_CONFLICT":
		return exitcode.Conflict
	// Install-memory target ownership changed while the native write acquired
	// its locks: a state conflict, never a request to retry automatically.
	case code == "INSTALL_TARGET_CHANGED":
		return exitcode.Conflict
	// Question refusals (hadron-server #1641, src/lib/questions/index.ts
	// QuestionRefusalCode; `hadron question`, cli#1335, cli#2465). QUESTION_NOT_FOUND and
	// QUESTION_LOG_NOT_FOUND ride the _NOT_FOUND suffix rule (4).
	// Who-may refusals are permissions, so 8:
	case code == "QUESTION_FORBIDDEN" || code == "QUESTION_NOT_DECIDER" ||
		code == "QUESTION_NOT_ASKER" || code == "QUESTION_IMPERSONATION_REFUSED":
		return exitcode.Forbidden
	// Inputs the caller fixes: the ask/amend payload (QUESTION_INVALID names the
	// bad field by JSON pointer), a decider outside the log's eligible set, a
	// tier the request cannot use, an answer naming an option the question does not
	// have, an assignee who is not one of its deciders, a log placed in a Memory that
	// cannot hold one (choose another), or a filter over a log too large to filter
	// (drop it):
	case code == "QUESTION_INVALID" || code == "QUESTION_TIER_TOO_LOW" ||
		code == "QUESTION_DECIDER_NOT_ELIGIBLE" || code == "QUESTION_RECOMMENDATION_MISSING" ||
		code == "QUESTION_UNKNOWN_OPTION" || code == "QUESTION_ASSIGNEE_NOT_DECIDER" || code == "QUESTION_LOG_ENCRYPTED" ||
		code == "QUESTION_LOG_MIRRORED" || code == "QUESTION_LOG_SYSTEM_MEMORY" ||
		code == "QUESTION_LOG_ANONYMOUS_MEMORY" || code == "QUESTION_LOG_TOO_LARGE_FOR_FILTER":
		return exitcode.Usage
	// The question's or log's state forbids the change until something else
	// changes (already answered, withdrawn, no answer to take back; a log already
	// at that loc): retrying blind will not help, so 5. QUESTION_CONTAINED and
	// QUESTION_[LOG_]NOT_APPROVABLE come from node delete/move/approve, not from
	// the question group, and stay on the default until measured there. (S2 removed
	// QUESTION_PART_RENUMBER, QUESTION_SUPERSEDED and QUESTION_ANSWERED_DECIDED.)
	case code == "QUESTION_LOG_EXISTS" || code == "QUESTION_ANSWER_IMMUTABLE" ||
		code == "QUESTION_WITHDRAWN" || code == "QUESTION_NOT_ANSWERED" || code == "QUESTION_ANSWERED":
		return exitcode.Conflict
	// Task integrations (cli#1524, hadron-server#3125; plan
	// plans:1524-find-untracked §4). Literal rows, ahead of the suffix rules:
	// _NOT_INSTALLED and _REQUIRED would otherwise file the configuration-state
	// codes under usage.
	//   - The caller fixes the value or argument: 2.
	//   - The installation is not granted the read (a permission, or this
	//     repository); an org owner widens the grant: 8 (exitcode.Forbidden).
	//     GITHUB_PERMISSION_MISSING → 8 is #1524's acceptance (V45 point 11).
	//   - Org or App configuration state that retrying cannot change (no
	//     installation, a token that does not match it, an App with no
	//     organization), and a stale expectedRevision (re-read, then write): 5.
	//   - A caller kind that may not claim yet (an App key or run; interim,
	//     V45 point 13): 8.
	//   - GitHub itself unreachable: 7, the retry-later class.
	case code == "TASK_INTEGRATION_INVALID" || code == "TASK_INTEGRATION_REPOSITORY_NOT_CONNECTED" ||
		code == "TASK_INTEGRATION_TEAM_UNKNOWN" || code == "GITHUB_INVALID_ARGUMENT" || code == "PROPERTIES_KEY_RESERVED" ||
		// cli#3551: a __proto__ key in JSON a memory, node, edge or task write sends (hadron-server#5760),
		// the same caller-input refusal as PROPERTIES_KEY_RESERVED from the other writers: 2.
		code == "JSON_KEY_RESERVED":
		return exitcode.Usage
	case code == "GITHUB_PERMISSION_MISSING" || code == "GITHUB_REPOSITORY_NOT_ALLOWED" || code == "TASK_CLAIM_PRINCIPAL_UNSUPPORTED":
		return exitcode.Forbidden
	case code == "GITHUB_NOT_INSTALLED" || code == "GITHUB_TOKEN_SCOPE_MISMATCH" ||
		code == "TASK_INTEGRATION_ORG_REQUIRED" || code == "APP_PROPERTIES_CONFLICT":
		return exitcode.Conflict
	// cli#3209: finishAgentTask refuses a review-seat task that has no verdict
	// recorded (hadron-server seatVerdictGate, before any write). It is the
	// task's state, fixed by recording the verdict and finishing again, like
	// TASK_ENDED: 5. A literal row, ahead of the _REQUIRED suffix rule's usage
	// exit below.
	case code == "SEAT_VERDICT_REQUIRED":
		return exitcode.Conflict
	// cli#3184 (ruling in the gate comment): a memory create whose derived name kept colliding
	// until the server's bounded retry ran out answers MEMORY_URN_CONFLICT with NO URN for the
	// App personal and private classes. It is a state conflict, like the *_ALREADY_EXISTS codes:
	// 5. The caller is never shown a URN the server did not send.
	case code == "MEMORY_URN_CONFLICT":
		return exitcode.Conflict
	// cli#3280 (hadron-server#5184): updateMemory with a `urn` on an App personal or private
	// memory answers APP_MEMORY_SLUG_FIXED (extension memoryClass) and applies nothing. The
	// slug of such a memory is fixed and there is no rename (hadron-cli#3186 was closed not
	// planned), so it is a request the server will not honour, whatever the caller does: 2.
	case code == "APP_MEMORY_SLUG_FIXED":
		return exitcode.Usage
	case code == "GITHUB_UNAVAILABLE":
		return exitcode.Unavailable
	// cli#3681 (hadron-server teamReadBudget; raised by the roster, matching,
	// alarm and utilization team reads): the server answered that the read
	// budget is busy, extensions retryable: true. Nothing is wrong with the
	// request, so it is exit 7 (try again later), not the generic 1. The CLI
	// itself never retries.
	case code == "TEAM_READ_BUSY":
		return exitcode.Unavailable
	// S12b defect links (hadron-cli#2189, hadron-server#4280): a caller who may
	// read the task but not link is refused, not missing; a task that is not a
	// PR build task, or a head never frozen on it, is the task's state, which a
	// retry cannot change. An unreadable task is TASK_NOT_FOUND (exit 4).
	case code == "DEFECT_LINK_FORBIDDEN":
		return exitcode.Forbidden
	case code == "PR_REFERENCE_MISSING" || code == "DEFECT_HEAD_NOT_FROZEN":
		return exitcode.Conflict
	// Node writes (cli#1341): a hard delete of a node with edges to other
	// memories needs --cascade-cross-memory-edges, an argument the caller
	// fixes; an inline --edge whose loc another edge of the node already
	// holds is a state conflict.
	case code == "CROSS_MEMORY_EDGES":
		return exitcode.Usage
	case code == "EDGE_LOC_CONFLICT":
		return exitcode.Conflict
	// Served boot-prompt read (cli#1853 R5, hadron-server#3846): the four serve
	// refusals are configuration state and keep exit 1 (cli#1776); serverCode is
	// the branchable signal. AGENT_NOT_FOUND rides the suffix rule (4).
	case code == "BOOT_PROMPT_NOT_SET" || code == "BOOT_PROMPT_TARGET_DELETED" || code == "BOOT_PROMPT_NOT_APPROVED" || code == "BOOT_PROMPT_NOT_SIGNED":
		return exitcode.Error
	// Boot compile: explicit classifications precede generic suffix handling
	// (GRANT_REQUIRED is an authority refusal, not a missing argument).
	case code == "BOOT_PROMPT_COMPILE_NOT_PERMITTED" || code == "BOOT_PROMPT_GRANT_REQUIRED":
		return exitcode.Forbidden
	// #2308: a worker holds no signed schedule.create grant. An authority
	// refusal like the boot-prompt one above, so it precedes the _REQUIRED
	// suffix rule (create moves from 2 to 8; the path is latent while
	// WORKER_TRIGGER_GRANT_ENFORCED is off).
	case code == "TRIGGER_GRANT_REQUIRED":
		return exitcode.Forbidden
	// The dark-session restart's grant gate (hadron-cli#3050 over
	// hadron-server#4930, cor:agt:070:08 S4a / cor:acl:140:02): a caller
	// without a covering worker.session.restart grant — or one that does not
	// name the target — gets this ONE refusal, before anything about the
	// target is read. An authority refusal like the two above, so it
	// precedes the _REQUIRED suffix rule, which would read it as a missing
	// argument; the remedy is a signed grant, not a different flag.
	case code == "RESTART_GRANT_REQUIRED":
		return exitcode.Forbidden
	case code == "BOOT_PROMPT_TARGET_RETIRED" || code == "BOOT_PROMPT_NO_SOURCE" || code == "BOOT_PROMPT_SOURCE_INVALID" || code == "BOOT_PROMPT_INCLUDE_RETIRED" || code == "BOOT_PROMPT_INCLUDE_REVISION_UNAVAILABLE":
		return exitcode.Conflict
	case code == "BOOT_PROMPT_INCLUDE_UNAVAILABLE":
		return exitcode.NotFound
	case code == "BOOT_PROMPT_INCLUDE_CYCLE" || code == "BOOT_PROMPT_INCLUDE_TOO_DEEP" || code == "BOOT_PROMPT_INCLUDE_SOURCE_DISALLOWED" || code == "BOOT_PROMPT_INCLUDE_MALFORMED" || code == "BOOT_PROMPT_COMPILE_LIMIT_EXCEEDED":
		return exitcode.Usage

	// S1/R57 self delivery: stale session/proof requires a fresh binding/read.
	case code == "WAKE_PROOF_STALE":
		return exitcode.Conflict
	case code == "WAKE_PROOF_INVALID":
		return exitcode.Usage
	case code == "WAKE_PROOF_REQUESTER_MISMATCH":
		return exitcode.Forbidden
	// A worker's session may not acknowledge wakes (cor:agt:080:17); the
	// person behind it does, as themselves (cli#1279).
	case code == "WAKE_ACK_FORBIDDEN":
		return exitcode.Forbidden
	// Only the worker, its holder or the App manager may change a worker's
	// wake settings (cor:agt:080:21; cli#1292).
	case code == "WAKE_SETTINGS_FORBIDDEN":
		return exitcode.Forbidden
	// Only whoever manages the App or the worker's holder, as a person acting
	// as themselves, may isolate a worker or clear it (cor:agt:080:29; cli#911
	// B2): an authority, so it precedes the _REQUIRED rule. Setting is refused
	// UNAVAILABLE until S7b is on (server#2130): the platform's state, which no
	// input changes.
	case code == "WORKER_ISOLATION_FORBIDDEN":
		return exitcode.Forbidden
	case code == "WORKER_ISOLATION_UNAVAILABLE":
		return exitcode.Conflict
	// The cast's reporting choice (cli#933, hadron-server#2468): all three are
	// the caller's own arguments, so usage. Literal rows, because _CONFLICT
	// would otherwise read as a state conflict (5) and the choice is not state.
	case code == "WORKER_TEAM_CHOICE_CONFLICT" || code == "WORKER_TEAM_CHOICE_INVALID" || code == "WORKER_TEAM_CHOICE_REQUIRED":
		return exitcode.Usage
	// S9 settings (#911): invalid candidates are input errors; a live ticker
	// conflict or unavailable standby behavior requires a state change.
	case code == "DELIVERY_SETTINGS_OUT_OF_RANGE" || code == "DELIVERY_SETTINGS_CONFLICT" || code == "TICKER_SETTINGS_OUT_OF_RANGE":
		return exitcode.Usage
	case code == "TICKER_SETTINGS_CONFLICT" || code == "DELIVERY_STANDBY_UNAVAILABLE":
		return exitcode.Conflict
	// A ticker subscription cannot work until the Agent's lifecycle changes.
	case code == "TICKER_ON_SHORT_LIVED":
		return exitcode.Conflict
	// Comment operations retain typed permission, input and state refusals.
	case code == "COMMENT_FORBIDDEN" || code == "COMMENT_NOT_AUTHOR" || code == "COMMENT_ADMIN_REQUIRED" || code == "COMMENT_IMPERSONATION_REFUSED":
		return exitcode.Forbidden
	case code == "COMMENT_TARGET_IS_COMMENT" || code == "COMMENT_MEMORY_NOT_COMMENTABLE" || code == "COMMENT_ANCHOR_REVISION_INVALID" || code == "COMMENT_NOT_TOP_LEVEL" || code == "COMMENT_BODY_INVALID" || code == "COMMENT_MOVE_UNCOMMENTABLE" || code == "COMMENT_MERGE_FOLDS_THREADS" || code == "COMMENT_NOT_APPROVABLE":
		return exitcode.Usage
	case code == "COMMENT_OPEN_THREAD_EXISTS" || code == "COMMENT_ANCHOR_REVISION_UNAVAILABLE" || code == "COMMENT_DELETED" || code == "COMMENT_THREAD_STATE":
		return exitcode.Conflict
	// Ticker commands (#923): permission/consent, fixable input and current
	// state are distinct refusals; none is an internal server fault.
	case code == "TICKER_CADENCE_NEEDS_CONSENT" || code == "SUBSCRIBE_CADENCE_NEEDS_HOLDER" || code == "SUBSCRIBE_FORBIDDEN":
		return exitcode.Forbidden
	case code == "TICKER_CADENCE_OUT_OF_RANGE" || code == "TICKER_QUIET_HOURS_INVALID":
		return exitcode.Usage
	case code == "TICKER_NAME_TAKEN" || code == "TICKER_LIMIT_REACHED" || code == "TICKER_TEMPLATE_LIMIT_REACHED":
		return exitcode.Conflict
	// Model-group refusals (hadron-cli#2428, ruling on the issue): the Agent or
	// App already holds the most groups allowed, or the Agent's owner changed
	// during the write. Both are state, not the argument, and a same-call retry
	// can't succeed, like TICKER_LIMIT_REACHED and INSTALL_TARGET_CHANGED.
	// Literal rows: there is no _LIMIT_REACHED or _CHANGED suffix rule, and one
	// would sweep in codes that don't belong.
	case code == "MODEL_GROUP_LIMIT_REACHED" || code == "AGENT_OWNERSHIP_CHANGED":
		return exitcode.Conflict
	// An owner's limit on what it may hold (hadron-server#5009, A7a; the nodes,
	// memories, Agents, Apps and asset-bytes doors, #5015, #5017): the owner's state,
	// not the argument, so a same-call retry cannot succeed until it frees room or
	// the limit is raised (hadron-cli#3072). A literal row, for the same reason as
	// above: there is no _LIMIT_REACHED suffix rule.
	case code == "OWNER_LIMIT_REACHED":
		return exitcode.Conflict
	// App member writes (cli#956, cor:dmo:050:04): a role the primary Agent's
	// policy does not list is an argument the caller fixes; the member cap and
	// the last-owner guard hold until the App's membership changes.
	case code == "InvalidRoleError":
		return exitcode.Usage
	case code == "MaxMembersExceededError" || code == "OrphanAppError":
		return exitcode.Conflict
	// Automation approval (cli#1071, hadron-server#2441): the automation changed
	// since the adopter looked, or nothing is adopted. Neither is fixed by
	// retrying the same call; the adopter has to run `automation approval`
	// again. The read-access refusals (#2434) carry FORBIDDEN.
	case code == "AUTOMATION_CHANGED" || code == "AUTOMATION_UNADOPTED":
		return exitcode.Conflict
	case code == "UNAUTHENTICATED":
		return exitcode.AuthRequired
	case code == "NOT_FOUND" || strings.HasSuffix(code, "_NOT_FOUND") || code == "AiServiceConfigNotFoundError":
		return exitcode.NotFound
	// Boot-prompt pointer writes (cli#916 C2, hadron-server#2219 S8). The
	// node is not a compiled prompt, has the wrong role, or sits in the wrong
	// memory: an argument the caller fixes, so 2. (BOOT_PROMPT_POINTER_NOT_FOUND
	// rides the _NOT_FOUND suffix above.) A pointer write from a bound worker
	// session is refused because the manager must act as themselves (R23):
	// a credential that is not permitted for this write, so 8.
	case code == "BOOT_PROMPT_POINTER_NOT_COMPILED" || code == "BOOT_PROMPT_POINTER_WRONG_ROLE" ||
		code == "BOOT_PROMPT_POINTER_WRONG_MEMORY":
		return exitcode.Usage
	case code == "BOOT_PROMPT_POINTER_SESSION_REFUSED":
		return exitcode.Forbidden
	// The approval gate's two refusals (cli#1466; hadron-server
	// bootPromptApproval.ts): approving through a worker session, or as a
	// principal that does not manage the App. Whoever manages the App approves,
	// as themselves (cor:dmo:120:02, cor:agt:040:18): a credential not
	// permitted for this write, like the pointer's, so 8.
	case code == "BOOT_PROMPT_APPROVAL_FORBIDDEN" || code == "BOOT_PROMPT_WORKER_SESSION_REFUSED":
		return exitcode.Forbidden
	// Agent management through a worker session (cli#3623, cor:agt:080:35,
	// Holger's V19): the worker is judged, not the person behind the session,
	// and a worker may not manage an Agent. The server also answers it for a
	// missing or unreadable target (its concealment), so the CLI adds nothing
	// and checks nothing of its own: a credential not permitted for this write,
	// like the boot-prompt refusals, so 8.
	case code == "AGENT_MANAGEMENT_WORKER_SESSION_REFUSED":
		return exitcode.Forbidden
	// An include tag the write adds or changes whose target is missing,
	// deleted or unreadable by the writer (hadron-server#2226, cor:dmo:150:04).
	// The server gives the three one answer naming only the authored tag, so
	// this is 4's "not found (or not visible to this principal)"; the CLI
	// looks nothing up and infers nothing about which case it was (cli#916).
	case code == "INCLUDE_TARGET_UNAVAILABLE":
		return exitcode.NotFound
	// URN_NOT_QUALIFIED (spec 022) is the server refusing a ref that is not
	// a PK and not a fully-qualified URN — an argument the caller can fix.
	// The CLI pre-checks App refs (cmdutil.CanonicalAppRef, #540), so this
	// is the mapping for every ref it still forwards unchecked.
	// Transfer argument refusals can be fixed by choosing a supported class,
	// source/destination owner, or reset option. CLASS_REQUIRED rides the
	// _REQUIRED rule below and exits the same way.
	// #1669: invalid App action code/current slug is caller-correctable input.
	case code == "APP_ACTION_CODE_INVALID":
		return exitcode.Usage
	// A filter or sort naming a field a strict collection does not declare
	// (hadron-server#5196, cor:api:170:03, cli#3200): the path can only be a
	// mistake in the caller's input. A literal row, since no suffix rule
	// matches. The server's message passes through; the CLI checks no schema.
	case code == "FIELD_NOT_DECLARED":
		return exitcode.Usage
	// startChat does not identify the App (hadron-server#5394, cor:cht:010:02, cli#3310): the
	// caller has neither an App credential nor the optional appRef (the CLI's global --app),
	// or names another App than the credential's. The caller fixes the call by naming the
	// right App, so it is a usage error (this also sets `hadron api`'s exit code), and the
	// server's message, which says how, passes through. A literal row: no suffix rule matches.
	case code == "CHAT_APP_NOT_IDENTIFIED":
		return exitcode.Usage
	// cli#3319: a server between hadron-server#5404 and #5446 answers DOOR_RETIRED, with extensions.replacement naming
	// the signed grant action, at the retired unsigned-grant doors. The CLI's own commands for them are gone (cli#3489);
	// the row stays for a raw `hadron api` call against such a server. Nothing a retry could change, and the caller fixes
	// it by using the replacement, so it is a usage error with the server's message.
	case code == "DOOR_RETIRED":
		return exitcode.Usage
	// Bulk template target cap is caller-correctable input, never truncation (#1701).
	case code == "BULK_TARGETS_TOO_MANY" || code == "BAD_USER_INPUT" || code == "GRAPHQL_VALIDATION_FAILED" || code == "URN_NOT_QUALIFIED" || code == "FEDERATION_NOT_SUPPORTED" ||
		code == "AiConfigValidationError" || code == "UnknownAiProviderError" ||
		code == "UNSUPPORTED_MEMORY_CLASS" || code == "MEMORY_TRANSFER_MEMBER_RESET_INVALID" ||
		code == "MEMORY_TRANSFER_USER_TARGET_UNSUPPORTED" || code == "MEMORY_TRANSFER_SAME_OWNER":
		return exitcode.Usage
	// Agent inheritance (hadron-server#1889, src/lib/agentBase.ts). The
	// licence trio is AUTHENTICATED-BUT-NOT-PERMITTED: the caller must hold
	// an active subscription (PUBLIC bases) or an org grant before extending
	// — a permission refusal, not an argument fix, and deliberately NOT the
	// _REQUIRED suffix rule's usage exit. The cycle/chain/in-use trio is
	// state: retrying blind cannot help until the graph or the Agent's use
	// changes (AGENT_IN_USE matches WORKER_IN_USE's precedent). AGENT_NOT_FOUND
	// rides the existing _NOT_FOUND suffix rule (4), including its concealed
	// base case.
	case code == "AGENT_ORG_GRANT_REQUIRED" || code == "AGENT_ORG_GRANT_INACTIVE" ||
		code == "AGENT_SUBSCRIPTION_REQUIRED":
		return exitcode.Forbidden
	// cli#1776 (hadron-server#3626): the owner of a personal App no longer
	// qualifies for the organization Agent it runs (the org licence lapsed).
	// Authenticated but not permitted, the same class as the licence trio
	// above, not the sibling boot-prompt serve refusals' exit 1 (those are
	// configuration states). Exit 8 was ruled at the gate (Xanthos); it is not
	// new law and may be overturned. No suffix rule matches (_INACTIVE is not
	// one), so without this case it fell to the default, exit 1.
	case code == "BOOT_PROMPT_INSTALL_LICENSE_INACTIVE":
		return exitcode.Forbidden
	case code == "AGENT_BASE_CYCLE" || code == "AGENT_BASE_CHAIN_TOO_LONG" || code == "AGENT_IN_USE":
		return exitcode.Conflict
	// Key supply the server refused (hadron-server#1817): BAD_UNLOCK_INPUT is
	// a malformed, channel-mismatched, or already-consumed operation key;
	// WRONG_KEY is a key that fails verification against an existing one. The
	// caller fixes the VALUE, the same shape as BAD_USER_INPUT — not a server
	// fault (1). Neither message ever echoes the key. The CLI pre-validates
	// the header shape (#846), so these arriving here means the server
	// disagreed about something the client could not check. Two shipped
	// surfaces draw these codes: link-user's operation key (#847), and the
	// global --unlock header (#1234), whose path-less context-time refusal is
	// typed earlier, in unlockRefusal; this table is the fallback (a resolver's
	// code, or the raw `hadron api` path).
	case code == "BAD_UNLOCK_INPUT" || code == "WRONG_KEY":
		return exitcode.Usage
	// hadron-cli#1234: --unlock named a memory that is not encrypted. The
	// caller fixes the invocation (drop that --unlock), so 2 like its siblings.
	case code == "NOT_ENCRYPTED":
		return exitcode.Usage
	// Approval/verification needs an active encryption session to read the
	// plaintext that is hashed. Renewing that session is authentication work.
	case code == "SESSION_EXPIRED":
		return exitcode.AuthRequired
	// The governed-kind refusal (hadron-server#1201, RoleGovernedError): a
	// write through a door its node's kind does not own, one touching two
	// kinds so no door can make it, or a restore no door performs yet
	// (server#1204). The CLI refuses the two-kind case itself, exit 2, when it
	// can read the node's kind (api.UpdateNodeByKind, cli#714); when it cannot,
	// the server refuses the same condition, and that must not exit
	// differently (cli#721). The rest of the class goes with it, since the
	// envelope carries no field telling the cases apart. It is a wrong-DOOR
	// refusal, not a permission one — the caller may hold full write access —
	// so not 8. The server's message says which case it is, and is kept whole.
	case code == "ROLE_GOVERNED":
		return exitcode.Usage
	// A write to a chat Channel's reserved address (hadron-server
	// LocProtectedError). The server's inventory has three remedies — use the
	// Channel's own operation, there is no operation that may do this here, or
	// recreate a deleted Channel whose address stays reserved — and none is a
	// permission (8) or a transient (7). Holger ruled all three exit 2, like
	// ROLE_GOVERNED (team chat #1697, cli#727). `extensions.channelLive` tells
	// the reservation apart, without an exit split — visible through `hadron
	// api`; the curated commands print the server's message, which says it.
	case code == "LOC_PROTECTED":
		return exitcode.Usage
	// A seq written on a node kind whose position the server owns
	// (SEQ_PROTECTED — chat-message/record, cor:dmo:090:02). Like LOC_PROTECTED
	// it is a wrong-door refusal, not a permission (8) or a transient (7), so
	// 2 (cli#1499).
	case code == "SEQ_PROTECTED":
		return exitcode.Usage
	// Deleted-node recovery (hadron-server#2234, cli#985). A restore under a
	// still-deleted ancestor needs a state change first (restore the ancestor,
	// whose URN the server's message names), so 5. A compiled boot prompt is a
	// wrong-door refusal like ROLE_GOVERNED, so 2. The role-writer refusals are
	// permission, so 8 — and they must precede the _REQUIRED suffix rule below,
	// which would otherwise file ROLE_WRITER_LEVEL_REQUIRED under usage.
	case code == "NODE_PARENT_DELETED":
		return exitcode.Conflict
	case code == "BOOT_PROMPT_COMPILED_WRITE":
		return exitcode.Usage
	case code == "ROLE_WRITER_LEVEL_REQUIRED" || code == "ROLE_WRITERS_UNSUPPORTED":
		return exitcode.Forbidden
	// The other two include write refusals (hadron-server#2165, cli#916). A
	// tag that would close a cycle is authored content that cannot be saved as
	// given; a direct edit or delete of a derived INCLUDE edge is a wrong
	// door (edit the tag in the content instead), like ROLE_GOVERNED, so not
	// 8. Literal cases, not an INCLUDE_ family: each code is mapped where it
	// has been read in the SDL. The server's message is kept whole.
	case code == "INCLUDE_CYCLE" || code == "INCLUDE_EDGE_DERIVED":
		return exitcode.Usage
	// Unknown, foreign and former heads share the same concealing refusal;
	// metadata admission remains a separate forbidden answer (#936).
	case code == "TEAM_CHAT_TEAM_HEAD_INVALID":
		return exitcode.NotFound
	case code == "TEAM_CHAT_TEAM_METADATA_FORBIDDEN":
		return exitcode.Forbidden
	// Team-chat duplicate and post-rate refusals are deliberate state
	// conflicts (#1306): posting again cannot help until the duplicate window
	// or rate window changes. Keep the server's message; never retry here.
	case code == "TEAM_CHAT_DUPLICATE" || code == "TEAM_CHAT_POST_RATE_LIMITED":
		return exitcode.Conflict
	// cli#3671: another turn of this chat is in flight (one at a time). State:
	// nothing was written, and the caller decides when to send the same key
	// again. QUOTA_EXCEEDED and RATE_LIMITED, its sibling refusals, are decided
	// to stay on the default 1.
	case code == "CHAT_TURN_BUSY":
		return exitcode.Conflict
	// Chat-history search refusals (#1327 over server#2882). A query outside
	// the length bound and a cursor that is not this search's are inputs the
	// caller fixes (2); a chat hosted in an encrypted memory is a state no
	// argument changes, refused and never answered as an empty page (5).
	case code == "TEAM_CHAT_SEARCH_QUERY_LENGTH" || code == "TEAM_CHAT_SEARCH_CURSOR_INVALID":
		return exitcode.Usage
	case code == "TEAM_CHAT_SEARCH_ENCRYPTED":
		return exitcode.Conflict
	// A ledger source pair already recorded with a different account, amount or
	// kind (hadron-server#5007, cli#3071): no retry of the same call can succeed.
	// A literal row: there is no _CONFLICT suffix rule, because some _CONFLICT
	// codes are the caller's own arguments (exit 2, above).
	case code == "IDEMPOTENCY_CONFLICT":
		return exitcode.Conflict
	// Transfer state refusals require a fresh preview or a change to the
	// source/destination state; retrying the same apply cannot help.
	case code == "CONFLICT" || strings.HasPrefix(code, "DUPLICATE_") ||
		code == "STALE_TRANSFER_PREVIEW" || code == "TARGET_HANDLE_REQUIRED" ||
		code == "MEMORY_TRANSFER_DEPENDENTS" || code == "MEMORY_TRANSFER_GROUP_OWNER_REQUIRED" ||
		code == "ENCRYPTED_MEMORY_TRANSFER_UNSUPPORTED" ||
		strings.HasSuffix(code, "_ALREADY_EXISTS") || strings.HasSuffix(code, "_TAKEN") ||
		// A drained resource (PERSONA_REGISTER_EXHAUSTED, #935) is a state
		// conflict: retrying won't help until the state changes.
		strings.HasSuffix(code, "_EXHAUSTED") ||
		// A duplicate node loc (#608). A LITERAL case, because this code is
		// PascalCase where every pattern above is SCREAMING_SNAKE: the server
		// stamps some extensions.code values from an Error CLASS NAME
		// (`NodeLocConflictError` is its own source of truth for the string),
		// so it matches none of them — not the literal, not a prefix, not a
		// suffix — and a duplicate loc fell through to the generic 1.
		//
		// Deliberately not a `*ConflictError` suffix family. The server has 93
		// PascalCase `*Error` class names, of which five are conflict-shaped
		// (IdempotencyConflictError, PositionConflictError, RootNameTakenError,
		// DuplicateAiServiceConfigNameError, and this one) — but a class name
		// only becomes a wire code where a resolver stamps it, and this is the
		// ONE I have observed on the wire. Mapping the other four would
		// document exit codes no caller may ever observe, which is the trap the
		// TEAM_ROLE comment below names. They are candidates, not omissions;
		// each needs its own measurement, and #608 records that.
		code == "NodeLocConflictError" || code == "DuplicateAiServiceConfigNameError" ||
		// A guarded write whose expectedRevision is stale (hadron-server#1352),
		// or whose target moved since it was read: the state changed under the
		// caller, who must re-read before trying again (cli#738).
		code == "NODE_WRITE_CONFLICT":
		return exitcode.Conflict
	// An ambiguous or unusable reference the caller can fix by passing a more
	// specific argument (TEAM_AGENT_AMBIGUOUS → --team-agent;
	// TEAM_AGENT_NOT_INSTALLED → an installed ref) is a usage error, and so
	// is an over-limit input the caller can shrink
	// (TEAM_CHAT_BODY_TOO_LARGE, #939).
	// A missing required argument (WORKER_NAME_REQUIRED, hadron-server#1050;
	// SEARCH_REPLACE_PLAN_REQUIRED, server#1459)
	// is the same shape: the caller fixes it by passing the flag. `worker
	// cast` refuses this one locally with the remedy, so the mapping is for
	// the paths that do not — an exit 1 for a plainly-fixable input would
	// read as a server fault.
	// APP_MANAGER_REQUIRED (#864, server setAgentTaskStallSchedule) names a
	// permission, not a missing argument: only whoever manages the App may
	// set its stall schedule. It must be matched before the _REQUIRED suffix
	// rule below, which would read it as a usage error.
	case code == "APP_MANAGER_REQUIRED":
		return exitcode.Forbidden
	// Stop signals (#911 B1 over server #2022): HOST_SCOPE_REQUIRED (a host
	// key acting beyond a HALT on its own host) and STOP_SIGNAL_SCOPE_FORBIDDEN
	// name an authority, not a missing argument, so they also precede the
	// _REQUIRED rule. STOP_SIGNAL_UNAVAILABLE (#2173) refuses a set while a
	// required worker's stop-notice lane is not freshly served: the platform's
	// state, which no input changes.
	case code == "HOST_SCOPE_REQUIRED" || code == "STOP_SIGNAL_SCOPE_FORBIDDEN":
		return exitcode.Forbidden
	case code == "STOP_SIGNAL_UNAVAILABLE":
		return exitcode.Conflict
	// The host poller's credential refusals (hadron-cli#831 over server #1876,
	// cor:agt:070:04): a person calling a host-only surface, and a key without a
	// live host:operate scope. Both name a CREDENTIAL that is not permitted, not
	// a missing argument, so they too precede the _REQUIRED suffix rule. A
	// launch grant that is unknown, expired, used, or not minted for the caller
	// is the same class: re-sending it cannot succeed.
	case code == "HOST_KEY_REQUIRED" || code == "APP_KEY_SCOPE_REQUIRED" || code == "LAUNCH_GRANT_INVALID":
		return exitcode.Forbidden
	// Resume claims (hadron-cli#842 over server #1956, cor:agt:020:03).
	// NOTHING_TO_RESUME is the one answer for absent, expired, used and
	// someone else's alike: there is nothing of yours to bind, which is
	// NotFound, the code `session log` gives "no active session". A refused
	// resume (the lifecycle gate: hold, dormancy, another live session) is the
	// state's answer, and the claim is spent, EXCEPT reason WORKER_MISMATCH
	// (#3822): that refusal comes before any write, so no claim is consumed and
	// no session is touched. RESUME_AMBIGUOUS needs no case:
	// the _AMBIGUOUS rule below already makes it Usage (name the worker).
	case code == "NOTHING_TO_RESUME":
		return exitcode.NotFound
	case code == "RESUME_REFUSED":
		return exitcode.Conflict
	// createResumeClaim on an ENDED session: the session's state, so a
	// Conflict like the rest; a rotation writes its claim with
	// `session end --resume-claim`, before the end, instead.
	case code == "SESSION_ENDED":
		return exitcode.Conflict
	// A role typed in beside an agent (cor:dmo:050:11, R222; hadron-cli#1087):
	// the role follows the agent, and the message names the agent's role. The
	// caller fixes it by dropping the flag, which is a usage error. `worker
	// cast` refuses the pair locally, so this is for older callers and other
	// paths that still send both.
	case code == "WORKER_ROLE_OVERRIDE_REFUSED":
		return exitcode.Usage
	case strings.HasSuffix(code, "_AMBIGUOUS") || strings.HasSuffix(code, "_NOT_INSTALLED") ||
		strings.HasSuffix(code, "_TOO_LARGE") || strings.HasSuffix(code, "_REQUIRED"):
		return exitcode.Usage
	// Invalid reporting inputs must be changed by the caller.
	case code == "WORKER_REPORTS_TO_SELF" || code == "WORKER_REPORTS_TO_CYCLE" || code == "WORKER_REPORTS_TO_OTHER_APP":
		return exitcode.Usage
	// A retired target or existing reporting claim requires a state change.
	case code == "WORKER_REPORTS_TO_RETIRED" || code == "WORKER_REPORTS_TO_HELD":
		return exitcode.Conflict
	case code == "WORKER_REPORTS_TO_FORBIDDEN":
		return exitcode.Forbidden
	// #428/#432: a worker with history refuses deletion, a retired worker
	// refuses new sessions/authorship, and a taken worker refuses binding
	// without force (hadron-server#940, the atomic takeover gate) — state
	// conflicts: retrying blind won't help until the state changes (cast a
	// new worker, pick another one, or take over with --force).
	// WORKER_HELD (hadron-server#1050) joins them: a name held by another
	// person refuses every binder but its holder, and retrying — with or
	// without --force — cannot change that. It is a Conflict for the same
	// reason its neighbours are, and it must NOT ride in on the `_TAKEN`
	// suffix rule above, which is the conflation cor:agt:020:09 names: a
	// held name is not a taken one, and only one of the two is forceable.
	// WORKER_HOLD_STALE (hadron-server#1084) joins them: the hold is not what
	// the caller asserted, so the release they described is not the release
	// that would happen. A state conflict, and it maps to the SAME exit code
	// the client-side re-read used to refuse with — deliberately, so the
	// contract `worker release` publishes does not move when the mechanism
	// behind it gets stronger (hadron-cli#522).
	//
	// It must NOT ride the `_STALE` shape into anything else: there is no
	// suffix rule here, because a code ending in _STALE is not automatically a
	// conflict and inventing the family would map codes nobody has defined.
	case code == "WORKER_EXTERNAL_ATTRIBUTION_UNCONFIRMED":
		// The caller must explicitly attest verified external absence; --yes
		// alone confirms deletion, not that separate input (server#1162).
		return exitcode.Usage
	// A worker with references or an unreleased stint; a stale casting that
	// changed concurrently; an unchanged agent; a role-less agent that cannot supply
	// a new role. The caller must choose another agent or change that state.
	// All are conflict (5), never idempotent success, under the cli#1336 gate.
	// WORKER_CENSUS_INCOMPLETE (cli#2959) is the server's fail-closed "reference
	// check did not finish": it ANSWERED and nothing was deleted, so the outcome is
	// known and the state the caller must change is time (retry) or the choice
	// (retire). That is a conflict, not unavailable (7), which is only for a request
	// or answer that never arrived.
	case code == "WORKER_CENSUS_INCOMPLETE":
		return exitcode.Conflict
	case code == "WORKER_IN_USE" || code == "WORKER_RETIRED" || code == "WORKER_TAKEN" ||
		code == "WORKER_HELD" || code == "WORKER_HOLD_STALE" ||
		code == "WORKER_CASTING_STALE" || code == "WORKER_AGENT_UNCHANGED" || code == "WORKER_AGENT_HAS_NO_ROLE":
		return exitcode.Conflict
	// Finding dispositions require an existing finding and a finished task.
	// Missing is NotFound; unfinished is a state conflict, never a safe retry.
	case code == "TASK_FINDING_NOT_FOUND":
		return exitcode.NotFound
	// cli#2514 (hadron-server#4414): a --worked-from reference the server will not take (unreadable, missing,
	// not runnable, repeated, or an eleventh) is an input the caller changes.
	case code == "TASK_ROLE_TASK_REFS_INVALID":
		return exitcode.Usage
	case code == "TASK_NOT_FINISHED":
		return exitcode.Conflict
	// The agent-task surface (hadron-cli#830 over server #1705/#1706). Who
	// may move a task or set availability is the server's rule
	// (cor:agt:050:08/:09, cor:agt:060:08/:09, cor:agt:050:20), so a
	// not-owner / not-assignee / not-in-the-alarm-chain / not-permitted
	// refusal is a permission one, not a usage one — the caller cannot fix
	// it by rewording the argument.
	case code == "TASK_NOT_OWNER" || code == "TASK_NOT_ASSIGNEE" ||
		code == "ALARM_NOT_IN_CHAIN" || code == "AVAILABILITY_NOT_PERMITTED" || code == "WORKER_LEAVE_ALONE_NOT_PERMITTED":
		return exitcode.Forbidden
	// Host operations (hadron-cli#871 over server #1876, cor:agt:070:03/:05).
	// Who may issue a worktree operation is the server's rule — a
	// permission. A type outside the closed set, a type in it that is not
	// issued yet, and a missing, extra or malformed argument are all inputs
	// the caller changes. A key already operating as another host is the
	// key's state: revoke host:operate first (cor:agt:070:04).
	case code == "HOST_OPERATION_NOT_PERMITTED":
		return exitcode.Forbidden
	case code == "HOST_OPERATION_TYPE_UNKNOWN" || code == "HOST_OPERATION_NOT_ISSUABLE" ||
		code == "BAD_HOST_OPERATION_ARGS":
		return exitcode.Usage
	// The platform's record of which workers each host runs (hadron-cli#2080
	// over hadron-server#4241). A field that is not its token shape is an input
	// the caller changes; who may write is the server's rule, a permission; an
	// existing assignment needs --replace (state), like WORKER_RETIRED above.
	// WORKER_NOT_FOUND is NotFound where it is mapped.
	case code == "BAD_HOST_ASSIGNMENT_ARGS", code == "BAD_LAUNCHER_PROFILE":
		// BAD_LAUNCHER_PROFILE (S1b, hadron-server#4230): a model, effort or
		// account profile that is not a profile token, or a family with no
		// launcher. An input the caller changes, like the shape refusal above.
		return exitcode.Usage
	case code == "HOST_ASSIGNMENT_NOT_PERMITTED":
		return exitcode.Forbidden
	case code == "HOST_ASSIGNMENT_EXISTS":
		return exitcode.Conflict
	case code == "APP_KEY_SCOPE_HOST_CONFLICT":
		return exitcode.Conflict
	// A team App's hosts (hadron-cli#3239 over hadron-server#5259, V1). A host
	// that is joined (or a live key that operates as it) needs --replace, and a
	// host whose worker has an open session cannot be removed (no force in C1,
	// ruling RC4): both are the host's state. Who may change a host's settings
	// is a permission; a malformed host id, label or interval is an input the
	// caller changes. join and remove refuse a caller who may not as FORBIDDEN,
	// createAppKey's gate; HOST_NOT_FOUND rides the _NOT_FOUND rule (4).
	case code == "AGENT_TEAM_HOST_EXISTS" || code == "AGENT_TEAM_HOST_HAS_OPEN_SESSIONS":
		return exitcode.Conflict
	case code == "AGENT_TEAM_HOST_NOT_PERMITTED":
		return exitcode.Forbidden
	case code == "BAD_AGENT_TEAM_HOST_ARGS":
		return exitcode.Usage
	// The poller's half (hadron-cli#831, #1709 slices 1-3). A malformed
	// registration and a session sent on a host call are inputs the caller
	// changes. A report the operation's state refuses (not collected yet,
	// already reported differently, a start whose session is not bound yet),
	// a refused launch bind, and the issue-time worker states are conflicts:
	// retrying blind does not help until the state moves.
	case code == "BAD_HOST_REGISTRATION" || code == "APP_KEY_SESSION_BOUND":
		return exitcode.Usage
	case code == "HOST_OPERATION_NOT_COLLECTED" || code == "HOST_OPERATION_ALREADY_REPORTED" ||
		code == "HOST_OPERATION_NOT_DONE" || code == "LAUNCH_REFUSED" ||
		code == "WORKER_NOT_HELD" || code == "WORKER_LIVE" || code == "WORKER_START_PENDING":
		return exitcode.Conflict
	// The dark-session restart's target-state refusals (hadron-cli#3050 over
	// hadron-server#4930, cor:agt:070:08 S4a): nothing ended and no use of
	// the grant spent, and a same-call retry cannot succeed until the state
	// moves — no open session to restart, nowhere to start it (no live host
	// lists the worker with a worktree), a paused team, a stopped worker —
	// Conflict, like their WORKER_LIVE / WORKER_NOT_HELD /
	// WORKER_START_PENDING neighbours directly above. WORKER_NOT_FOUND and
	// APP_NOT_FOUND ride the _NOT_FOUND rule below (4); WORKER_RETIRED and
	// WORKER_START_PENDING already have their rows here.
	case code == "NO_OPEN_SESSION" || code == "NO_LIVE_HOST" ||
		code == "TEAM_PAUSED" || code == "WORKER_STOPPED":
		return exitcode.Conflict
	// cli#1567: a distinct-assignees match that found nobody (reason NOBODY_FREE,
	// …) is the team's availability, not the caller's input: the call is valid and
	// succeeds once a worker is free, like the other state Conflicts here.
	case code == "TASK_MATCH_FAILED":
		return exitcode.Conflict
	// A lifecycle move the task's current state forbids — assigning an
	// already-assigned task, starting a finished one, acknowledging an alarm
	// whose first acknowledgement already stands. The state must change
	// before the same call can succeed, like every other Conflict here.
	// cli#3612 (cor:agt:050:08): a finish refused while a stated end condition does
	// not hold is the task's state, which can change (freeze the head, start the
	// seats), so a Conflict like the others here.
	case code == "TASK_INVALID_TRANSITION" || code == "TASK_ENDED" || code == TaskEndConditionUnmet ||
		code == "TASK_BLOCKER_CYCLE" || code == "TASK_BLOCKED" ||
		code == "ALARM_ALREADY_ACKNOWLEDGED":
		return exitcode.Conflict
	// cli#1962: releasing an outside item a task does not hold (a second
	// release included) is the task's state, not the argument.
	case code == "TASK_EXTERNAL_ID_NONE":
		return exitcode.Conflict
	// A party ref that names nobody valid (TASK_OWNER_INVALID /
	// TASK_ASSIGNEE_INVALID), an owner on a child task (the rule forbids it,
	// the caller drops the flag), or an eventId that is not an alarm — all
	// inputs the caller fixes. NOT_AN_ALARM is spelled without the _NOT_FOUND
	// shape because the event EXISTS; only its kind is wrong.
	// ALARM_NOT_ACKNOWLEDGEABLE (cli#3099 over server#4531, cor:agt:050:34)
	// is the same shape one step in: the alarm exists, but a team.dark alarm
	// has no chain and is never acknowledged — not a permission (nobody is in
	// a chain to be granted) and not a state that can change (it will never
	// become acknowledgeable). Like NOT_AN_ALARM, the caller fixes it by
	// naming a different event.
	case code == "TASK_OWNER_INVALID" || code == "TASK_ASSIGNEE_INVALID" ||
		code == "TASK_CHILD_OWNER_MISMATCH" || code == "NOT_AN_ALARM" ||
		code == "ALARM_NOT_ACKNOWLEDGEABLE":
		return exitcode.Usage
	// Task properties (hadron-cli#1118, server#2420): a value that is not an
	// object, over the 16 KiB bound, or against the team's task-properties schema
	// is an input the caller changes. A schema the server cannot use is the
	// team's configuration, not the caller's argument: a state that must change
	// first, like the other Conflict cases here.
	case code == "PROPERTIES_NOT_AN_OBJECT" || code == "PROPERTIES_TOO_LARGE" ||
		code == "PROPERTIES_SCHEMA_VIOLATION":
		return exitcode.Usage
	case code == "PROPERTIES_SCHEMA_UNUSABLE":
		return exitcode.Conflict
	// A write into an App that is uninstalled: the App's state, not the
	// caller's argument — Conflict, like WORKER_RETIRED above.
	case code == "APP_UNINSTALLED":
		return exitcode.Conflict
	// The App lifecycle refusals (cli#1917, hadron-server#3774): the App is
	// deleted (no undelete), or another installed App holds the handle a
	// reinstall needs. The App's state, not the argument.
	case code == "APP_DELETED" || code == "APP_URN_IN_USE":
		return exitcode.Conflict
	// An operation that requires a bound worker session, called without one.
	// The caller is AUTHENTICATED (a plain FORBIDDEN or 3 would misname it);
	// the fix is their own next command — `team session start --as <worker>` —
	// the same shape as WORKER_NAME_REQUIRED's "pass the flag".
	case code == "SESSION_NOT_BOUND":
		return exitcode.Usage
	// An already-existing role is a state conflict (TEAM_ROLE_EXISTS is
	// spelled without the _ALREADY_ the suffix rule matches).
	//
	// The register-invariant codes that used to live here —
	// TEAM_ROLE_NAME_MINTED, TEAM_ROLE_NAME_DUPLICATE, TEAM_ROLE_STALE,
	// TEAM_ROLE_IN_USE, TEAM_ROLE_NAME_OUT_OF_RANGE — went with the register
	// (hadron-server#1050). The server cannot return them, so a case here
	// would document an exit code no caller can ever observe.
	case code == "TEAM_ROLE_EXISTS":
		return exitcode.Conflict
	// A memory's config already has a rule for that role (hadron-server#1325
	// part b, createNodeRoleRule; cli#716). Spelled without the _ALREADY_ the
	// suffix rule matches, like TEAM_ROLE_EXISTS, so it fell through to the
	// generic 1 (measured on c9fa75a). The remedy is `rule update`, not a retry.
	case code == "NODE_ROLE_RULE_EXISTS":
		return exitcode.Conflict
	// A live template of that name already exists under the same owner
	// (hadron-server#1325 part c; cli#716 slice 2). The same _EXISTS spelling,
	// so the same literal case. HADRON_SERVER_NOT_CONFIGURED is deliberately
	// NOT mapped: it means the deployment has no hadron_server row — an
	// operator's fix, not the caller's — so the generic 1 is the honest code.
	// CONNECTION_PROVIDER_NOT_CONFIGURED (startConnection, cli#1352) is the same
	// class: the server has no OAuth client for that provider, so it too stays 1.
	case code == "MEMORY_CONFIG_TEMPLATE_EXISTS":
		return exitcode.Conflict
	// Draft spec corpora (hadron-server#1447; cli#777). These are the
	// corpus's STATE refusing the operation, so Conflict:
	//   - SPEC_CORPUS_NOT_DRAFT: reserve/renumber/backlinks/unresolved on a
	//     minted corpus. Minting is one-way, so no retry changes it; the remedy
	//     is a different command (spec new, spec supersede).
	//   - SPEC_CORPUS_MINT_BLOCKED: a real mint while a blocker remains. `spec
	//     mint` checks first and exits 5 itself when blocked, so this is the
	//     race where a blocker appeared between the check and the mint — the
	//     SAME exit either way, so the contract doesn't depend on who refused.
	//   - SPEC_CORPUS_BUSY: a write to the corpus was in flight when the mint
	//     tried to fence it. The server refused (it is not 7, which means the
	//     answer never arrived); retrying after the write lands succeeds.
	//   - SPEC_CORPUS_ENCRYPTED_UNSUPPORTED: backlinks/unresolved/renumber/mint
	//     scan the corpus text, which the server does not do for an encrypted
	//     memory yet. The memory's state refuses, like NOT_DRAFT; it is not a
	//     permission (8) and no argument the caller passes changes it.
	// Draft spec bulk preview can refuse a minted or mixed selection; apply
	// refuses a stale exact preview (#1459). All are state conflicts, so
	// re-preview or choose another corpus rather than retrying blindly.
	case code == "SEARCH_REPLACE_PLAN_STALE" || code == "SEARCH_REPLACE_NOT_DRAFT" || code == "SEARCH_REPLACE_MIXED_CORPUS" ||
		code == "SPEC_CORPUS_NOT_DRAFT" || code == "SPEC_CORPUS_MINT_BLOCKED" || code == "SPEC_CORPUS_BUSY" ||
		code == "SPEC_CORPUS_ENCRYPTED_UNSUPPORTED" || code == "REVISION_MISMATCH" || code == "TICKER_TEMPLATE_REVISION_MISMATCH" ||
		code == "NODE_IS_PLACEHOLDER" || code == "NODE_MINTED" ||
		// An Agent's revision delete (hadron-server#4488, cli#2533): the published
		// (pinned) revision and the Agent's only revision refuse, before any write,
		// as state conflicts (publish another first / there is nothing else to keep).
		// AGENT_HAS_NO_SYSTEM_MEMORY (hadron-server#5142/#5110, cor:dmo:050:01):
		// the Agent's system_memory_id is NULL — a broken invariant, not a product
		// path — typed so the wire does not mask it as INTERNAL_SERVER_ERROR. The
		// server refuses with it after admission and before any write, in
		// agentRevisions, revision create/publish/restore/delete, chat start and
		// repairAgentSystemMemory. Why 5 and not 7 or 1: the server answered (not
		// Unavailable) with a named, stable refusal an agent can branch on (not
		// the unnamed Error) — the Agent's state refuses, like its REVISION_*
		// siblings, and no argument the caller passes changes it. (Until the
		// schema refresh #3324 this rode the unmapped default, exit 1 — including
		// repair-system-memory, whose pass-through exit this moves to 5: same
		// state, same exit.)
		code == "REVISION_PUBLISHED" || code == "REVISION_ONLY" ||
		code == "AGENT_HAS_NO_SYSTEM_MEMORY":
		return exitcode.Conflict
	case code == "SEARCH_REPLACE_MAX_NODES_CHANGED":
		return exitcode.Usage
	// Passkey signing (hadron-server#1632, refusal codes ruled by Holger
	// #10430; cli#818). The _NOT_FOUND codes (SIGNER_NOT_FOUND,
	// SIGNING_REQUEST_NOT_FOUND) already exit 4 through the suffix rule, and
	// REVISION_MISMATCH / NODE_IS_PLACEHOLDER exit 5 above.
	//   - ENCRYPTED_MEMORY_NOT_APPLICABLE: the node's memory is encrypted, where
	//     signing does not apply. The memory's state refuses, like
	//     SPEC_CORPUS_ENCRYPTED_UNSUPPORTED: 5.
	//   - SIGNING_REQUEST_ENDED: withdrawing a request that already ended
	//     (extensions.state says how). It ends exactly once, so no retry helps: 5.
	//   - COMMENT_NOT_SIGNABLE: the ref names a comment, which is never
	//     signable. The caller names a different node, like NOT_A_TASK: 2.
	//   - SIGNING_REQUEST_NOT_REQUESTER: only the requester account may
	//     withdraw. Authenticated but not permitted: 8.
	case code == "ENCRYPTED_MEMORY_NOT_APPLICABLE" || code == "SIGNING_REQUEST_ENDED":
		return exitcode.Conflict
	case code == "COMMENT_NOT_SIGNABLE":
		return exitcode.Usage
	case code == "SIGNING_REQUEST_NOT_REQUESTER":
		return exitcode.Forbidden
	// A worker's grant request (hadron-server createGrant and
	// requestGrantSignature, cor:acl:140:05/:07; cli#1868, ruled R7). The
	// GRANT_NOT_FOUND / SIGNING_REQUEST_NOT_FOUND codes exit 4 through the
	// suffix rule.
	//   - GRANT_REQUESTER_NOT_WORKER, GRANT_HOLDER_NOT_ALLOWED: this session
	//     may not make this write, like BOOT_PROMPT_WORKER_SESSION_REFUSED: 8.
	//   - GRANT_NOT_MANAGER (revokeGrant, cor:acl:140:05, cli#2680): the caller may
	//     not revoke this grant. The server answers "not allowed" and "does not
	//     exist or cannot be seen" with this one code, so the CLI cannot tell them
	//     apart and reports the permission class: 8.
	//   - GRANT_ACTION_UNKNOWN, GRANT_VALUES_INVALID, GRANT_TERMS_INVALID: the
	//     caller's own input, which it fixes: 2.
	//   - GRANT_NOT_PENDING, GRANT_EXPIRED, GRANT_TERMS_UNREPRESENTABLE: the
	//     grant's (or its stored terms') state, which no retry changes: 5.
	//   - GRANT_NOT_REQUESTER (withdrawGrant, cli#1846): only the recorded
	//     requester may withdraw a grant: 8.
	case code == "GRANT_REQUESTER_NOT_WORKER" || code == "GRANT_HOLDER_NOT_ALLOWED" || code == "GRANT_NOT_MANAGER" || code == "GRANT_NOT_REQUESTER":
		return exitcode.Forbidden
	case code == "GRANT_ACTION_UNKNOWN" || code == "GRANT_VALUES_INVALID" || code == "GRANT_TERMS_INVALID":
		return exitcode.Usage
	// cli#3586 (hadron-server#5489, server 0.87.0): a task-family role (task,
	// task.*) set on a node that is not runnable. The caller's own input, which
	// it fixes (--runnable, or another --role): 2. The server's message is fixed
	// and names neither node type nor role; it is printed as is. A server without
	// the rule never sends the code.
	case code == "TASK_ROLE_NOT_RUNNABLE":
		return exitcode.Usage
	case code == "GRANT_NOT_PENDING" || code == "GRANT_EXPIRED" || code == "GRANT_TERMS_UNREPRESENTABLE":
		return exitcode.Conflict
	// A selection of grants (requestGrantSelectionSignature, cor:acl:140:07;
	// cli#3197): the list itself is the caller's input, which it fixes: 2. The
	// per-grant codes are the one-grant request's, mapped above.
	case code == "SELECTION_EMPTY" || code == "SELECTION_TOO_LARGE" || code == "SELECTION_DUPLICATE_GRANT" || code == "SELECTION_MIXED_APPS":
		return exitcode.Usage
	// cli#2631 (issuing a secret read client): auto-delete needs a window or read
	// budget: the caller's own input (2). cli#2720: SECRET_AUTO_DELETE_NOT_ALLOWED
	// (the caller neither manages the App nor wrote the secret's current version) is
	// a permission refusal like GRANT_HOLDER_NOT_ALLOWED above (8), the server's
	// message kept. SECRET_AUTO_DELETE_NOT_AVAILABLE is what a server without the
	// deletion answered; it keeps its mapping (2). A superseded issuer, or too many
	// live clients on one secret, is the state of the secret, which no retry changes
	// (5). Unmapped, they would fall to exit 1 and hide the cause behind
	// "something failed".
	case code == "SECRET_AUTO_DELETE_NOT_AVAILABLE" || code == "SECRET_AUTO_DELETE_NEEDS_LIMIT":
		return exitcode.Usage
	case code == "SECRET_AUTO_DELETE_NOT_ALLOWED":
		return exitcode.Forbidden
	case code == "SECRET_READ_CLIENT_SUPERSEDED" || code == "SECRET_READ_CLIENT_LIMIT":
		return exitcode.Conflict
	// cli#2738 (protected-secret changes, hadron-server#3999 S4): a change of a
	// protected secret is STAGED for a person's passkey instead of applied, and
	// too many open requests on one secret is refused. Both are the secret's
	// state, which no retry changes: 5. Unmapped they would fall to exit 1.
	//
	// cli#3280: so is the App's own cap on open staged changes (SECRET_CHANGE_APP_LIMIT; the number is the server's):
	// the App's state, which no retry changes until some
	// are completed or expire.
	//
	// cli#3305: and so is the per-requester share of open staged changes
	// (SECRET_CHANGE_REQUESTER_LIMIT, "Too many open secret changes for this
	// requester."; cor:sec:070:02): the requester's own open requests, which no
	// retry changes. It is a sibling of the two caps above and shares their class.
	case code == "SECRET_PROTECTED_NEEDS_PASSKEY" || code == "SECRET_CHANGE_REQUEST_LIMIT" || code == "SECRET_CHANGE_APP_LIMIT" ||
		code == "SECRET_CHANGE_REQUESTER_LIMIT":
		return exitcode.Conflict
	// cli#2664 (revealing a value): a known client that is not live now (spent,
	// pending, not started, expired, revoked, its issuer gone) or whose secret was
	// deleted is the client's STATE, which no retry changes: 5. Two reveals in one
	// operation is the caller's own input: 2 (this CLI sends one, so it cannot occur
	// from here). SECRET_READ_CLIENT_NOT_FOUND keeps its _NOT_FOUND suffix mapping (4).
	case code == "SECRET_READ_CLIENT_SPENT" || code == "SECRET_READ_CLIENT_PENDING" || code == "SECRET_READ_CLIENT_NOT_STARTED" ||
		code == "SECRET_READ_CLIENT_EXPIRED" || code == "SECRET_READ_CLIENT_REVOKED" || code == "SECRET_READ_CLIENT_ISSUER_GONE" ||
		code == "SECRET_DELETED":
		return exitcode.Conflict
	case code == "SECRET_REVEAL_ONE_PER_OPERATION":
		return exitcode.Usage
	// These are invalid inputs. The CLI validates or constructs them before
	// calling the draft door; if one arrives anyway, keep its typed category.
	case code == "SEARCH_REPLACE_NO_SELECTION" || code == "SEARCH_REPLACE_NO_FIELDS" || code == "SEARCH_REPLACE_BAD_LIMIT":
		return exitcode.Usage
	// A LOCKED rule (written by a required template; hadron-server#1334,
	// cli#716 slice 3). Since Holger's 2026-09-27 ruling it refuses EVERY
	// caller on an ordinary update or delete, admins included, so it is the
	// rule's STATE — Conflict, remedy `rule unlock` — not a permission.
	// `rule update|rm` add that remedy to the message. The one place the same
	// code means "you lack lock authority" is unlockNodeRoleRule itself, and
	// `rule unlock` maps it to 8 there, where the caller is known.
	case code == "RULE_LOCKED":
		return exitcode.Conflict
	// A template rule whose task was deleted refuses the whole apply
	// (hadron-server#1334). The STORED template is the problem, not the
	// caller's input, and the remedy is `template update`, so a state conflict.
	case code == "NODE_ROLE_RULE_REF_BROKEN":
		return exitcode.Conflict
	// #1325 part b's argument refusals, each measured falling through to the
	// generic 1 on c9fa75a (cli#716 audit):
	//   - INVALID_NODE_ROLE: a rule key outside the #1322 grammar. Its
	//     extensions.reason (EMPTY | TOO_LONG | BAD_SEGMENT) names which rule
	//     was broken; the prose is not the contract, and the server's message
	//     is shown whole.
	//   - NOT_A_TASK: an author/validation reference naming a node that exists
	//     and is readable but is not a runnable task (extensions.field says
	//     which). A missing or unreadable node is NODE_NOT_FOUND instead (4).
	// Both are a value the caller can fix, so Usage — not a permission (8) or
	// a state conflict (5).
	case code == "INVALID_NODE_ROLE" || code == "NOT_A_TASK":
		return exitcode.Usage
	// #619 — AUTHENTICATED BUT NOT PERMITTED. Both reached scripts as the
	// generic 1 before exitcode.Forbidden existed, indistinguishable from a
	// bug or an outage on the one class a caller can actually act on.
	//
	// FORBIDDEN is the platform's general refusal (23 SDL sites, and
	// hadron-server#1220 migrates ~59 more onto it).
	// CHANNEL_HOST_NOT_WRITABLE is createTeamChatMessage's successor to the
	// retired SESSION_NOT_IN_APP / SESSION_WORKER_NOT_IN_APP: a worker may
	// author only where the on-behalf-of user may write the host memory.
	//
	// LITERAL CASES, NOT A `_NOT_WRITABLE` SUFFIX FAMILY, and the reason is
	// measured rather than cautious: the only other codes with that suffix are
	// HOST_MEMORY_NOT_WRITABLE and HOST_MEMORY_NOT_READABLE, which are members
	// of the RegisterDisclosure ENUM — rendered values explaining why an
	// attendee cannot act on a row, never an extensions.code. A suffix rule
	// would document an exit no caller can ever observe, which is the trap
	// review:map-new-server-error-codes names and which #619's own first draft
	// fell into with CHANNEL_DELETED (also an enum member, also never a code).
	// PERMISSION_DENIED is an asset ownership/write/admin refusal, including
	// typed server#2979 toggles (dadc314a); cli#1530 deliberately shares exit 8.
	case code == "FORBIDDEN" || code == "PERMISSION_DENIED" || code == "CHANNEL_HOST_NOT_WRITABLE":
		return exitcode.Forbidden
	// Team attention errors from the legacy and paged server operations.
	//
	// An older server may still carry the operator+App pilot allowlist.
	// Its FEATURE_NOT_AVAILABLE response is a refusal (8), not an outage (7).
	case code == "FEATURE_NOT_AVAILABLE":
		return exitcode.Forbidden
	// A token or proof the server did not sign for this operator+App, and a
	// mark-read past the Channel head: arguments the caller can fix. (Its
	// siblings SWITCHOVER_CONFIRMATION_REQUIRED — since "now" is refused — and
	// TEAM_ATTENTION_SCOPE_TOO_LARGE already exit 2 by the suffix rule above.)
	case code == "INVALID_ATTENTION_TOKEN" || code == "INVALID_ATTENTION_PAGE" || code == "INVALID_SWITCHOVER_PROOF" ||
		code == "SEQ_BEYOND_WATERMARK":
		return exitcode.Usage
	// State moved under a valid token or proof: poll again without --since,
	// or preview the switchover again.
	case code == "ATTENTION_TOKEN_STALE" || code == "TEAM_ATTENTION_STALE_PAGE" || code == "SWITCHOVER_PROOF_STALE":
		return exitcode.Conflict
	// hadron-cli#1879: the signing switch-on token was missing, forged, expired
	// or for a preview that has since changed. A blind retry cannot help; the
	// caller previews again. Not Usage: the CLI chose the token, not the caller.
	// BOOT_PROMPT_SIGNING_NOT_CONFIGURED is deliberately NOT mapped (R11, exit 1):
	// it fires only when the server has no JWT_SECRET for the token signer, an
	// operator state the caller cannot fix (production refuses to boot that way).
	case code == "BOOT_PROMPT_SIGNING_PREVIEW_STALE":
		return exitcode.Conflict
	default:
		return exitcode.Error
	}
}

// ExitCodeForExtension also classifies typed refusal codes carried in a
// successful transfer preview's blockers, where there is no GraphQL error for
// MapError to inspect. The preview and apply paths must exit consistently.
func ExitCodeForExtension(code string) int { return codeForExtension(code) }

// IsUnknownGraphQLArgument permits a compatibility retry only when every
// parsed error is the specific schema refusal, never a mixed business failure.
// #817/server#1633 pin gqlgen's unknown-argument wording; Diego also observed
// that exact envelope on production during the #819 blind review. A wording
// change fails closed rather than silently dropping session attribution.
func IsUnknownGraphQLArgument(err error, argument, field string) bool {
	errs := graphQLErrors(err)
	if len(errs) == 0 {
		return false
	}
	prefix := `Unknown argument "` + argument + `" on field "` + field + `".`
	for _, e := range errs {
		if e == nil || !strings.HasPrefix(e.Message, prefix) {
			return false
		}
		code := extensionCode(e)
		if code != "" && code != "GRAPHQL_VALIDATION_FAILED" {
			return false
		}
	}
	return true
}

// AppMemberWriteRefused reports whether err is a DEFINITE refusal of an
// ensureAppMember / removeAppMember call: the server threw before the write,
// inside the authorized transaction, so nothing changed. Anything else —
// transport failures, a data+errors partial, a masked INTERNAL_SERVER_ERROR —
// is outcome unknown, because ensureAppMember re-reads the row AFTER commit and
// a failure there is reported although the upsert committed (#956).
//
// The typed refusals are InvalidRoleError, MaxMembersExceededError and
// OrphanAppError; the server's `Forbidden: …` arrives as plain text under
// INTERNAL_SERVER_ERROR, so it is recognised by its message prefix. EVERY error
// in the list must qualify; one unrecognized entry keeps the answer ambiguous.
//
// An error is a root refusal only when its path names no field below the
// mutation itself: a nested-field error (path ["ensureAppMember","user",…]) means
// the resolver RAN and returned a row, so the write may have committed whatever
// code the nested error carries. Callers must also treat a populated result next
// to an error as unknown (see memberWriteError) — this function sees only errors.
// Like EndRefusedBeforeCommit, call it BEFORE MapError wraps.
func AppMemberWriteRefused(err error) bool {
	list := graphQLErrors(err)
	if len(list) == 0 {
		return false
	}
	for _, e := range list {
		if e == nil || len(e.Path) > 1 {
			return false
		}
		switch extensionCode(e) {
		case "InvalidRoleError", "MaxMembersExceededError", "OrphanAppError",
			"NOT_FOUND", "UNAUTHENTICATED", "BAD_USER_INPUT", "FORBIDDEN":
			continue
		}
		if !strings.HasPrefix(strings.TrimSpace(e.Message), "Forbidden:") {
			return false
		}
	}
	return true
}

// ExtensionString returns the first non-empty string extensions[key] of err's
// GraphQL errors (TASK_MATCH_FAILED's extensions.reason, cli#1567). Call it on
// the RAW error; the value is server text, so a caller echoing it bounds it.
func ExtensionString(err error, key string) (string, bool) {
	for _, e := range graphQLErrors(err) {
		if e == nil {
			continue
		}
		if v, ok := e.Extensions[key].(string); ok && v != "" {
			return v, true
		}
	}
	return "", false
}

// ExtensionInt returns the first integer extensions[key] of err's GraphQL
// errors (a batch refusal's 1-based extensions.position, cli#1565). Call it on
// the RAW error. ok is false when no error carries the key as a whole number.
func ExtensionInt(err error, key string) (int, bool) {
	for _, e := range graphQLErrors(err) {
		if e == nil {
			continue
		}
		switch v := e.Extensions[key].(type) {
		case int:
			return v, true
		case int64:
			return int(v), true
		case float64:
			if v == float64(int(v)) {
				return int(v), true
			}
		case json.Number:
			if n, perr := v.Int64(); perr == nil {
				return int(n), true
			}
		}
	}
	return 0, false
}

// BulkTemplateApplyRefusedBeforeWrite recognizes only documented root-call
// refusals. A nested projection error can happen after per-target commits.
func BulkTemplateApplyRefusedBeforeWrite(err error) bool {
	if FromNon200Envelope(err) {
		return false
	}
	if IsSchemaSkew(err) {
		return true
	}
	list := graphQLErrors(err)
	if len(list) == 0 {
		return false
	}
	for _, e := range list {
		if e == nil || len(e.Path) > 1 {
			return false
		}
		switch extensionCode(e) {
		case "UNAUTHENTICATED", "FORBIDDEN", "BAD_USER_INPUT", "BULK_TARGETS_TOO_MANY", "MEMORY_CONFIG_TEMPLATE_NOT_FOUND", "CONFLICT":
		default:
			return false
		}
	}
	return true
}

// SupersededSessionEvidence projects only the server's independently read-gated
// current open session pair. A gateway fault, mixed error list or another
// refusal is not definitive supersession evidence. Never query to fill a gap.
// definitive is true for a code-only refusal too; both detail strings then
// remain empty so callers cannot distinguish unreadable from no open session.
func SupersededSessionEvidence(err error) (definitive bool, sessionID, startedAt string) {
	if !OnlyErrorCodes(err, "SESSION_SUPERSEDED") {
		return false, "", ""
	}
	// Guard the local extraction independently of OnlyErrorCodes, including
	// an error with a custom As method whose answer changes between reads.
	list := graphQLErrors(err)
	if len(list) == 0 || list[0] == nil {
		return false, "", ""
	}
	// Use the first refusal's pair as a unit; another error never fills a gap.
	e := list[0]
	id, idOK := e.Extensions["sessionId"].(string)
	stamp, timeOK := e.Extensions["startedAt"].(string)
	if !idOK || !timeOK || id == "" || stamp == "" {
		return true, "", ""
	}
	if _, parseErr := time.Parse(time.RFC3339, stamp); parseErr != nil {
		return true, "", ""
	}
	return true, id, stamp
}

// ErrorDetail is one GraphQL error of a failed call: its extensions.code
// ("" when it has none) and its message.
type ErrorDetail struct {
	Code    string
	Message string
}

// ErrorDetails lists the GraphQL errors err carries (nothing for a transport
// failure, or an HTTP error with no GraphQL body). Call it on the RAW error,
// before MapError.
func ErrorDetails(err error) []ErrorDetail {
	var out []ErrorDetail
	for _, e := range graphQLErrors(err) {
		if e != nil {
			out = append(out, ErrorDetail{Code: extensionCode(e), Message: e.Message})
		}
	}
	return out
}
