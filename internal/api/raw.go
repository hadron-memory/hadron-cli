package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// RawResult is the verbatim GraphQL response envelope.
type RawResult struct {
	Body   json.RawMessage
	Errors []rawError
}

type rawError struct {
	Message    string         `json:"message"`
	Extensions map[string]any `json:"extensions"`
}

// RawGraphQL posts an arbitrary query/mutation to the server and
// returns the raw response body. Used by `hadron api`. The returned
// error carries the mapped exit code when the response contains
// GraphQL errors.
func RawGraphQL(ctx context.Context, serverURL, token, query string, variables map[string]any, httpClient *http.Client) (*RawResult, error) {
	if err := RequireSecureURL(serverURL, token); err != nil {
		return nil, err
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 60 * time.Second}
	}
	if token != "" {
		httpClient = withSecureRedirects(httpClient)
	} else {
		httpClient = withSessionRedirects(httpClient)
	}
	payload, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, Endpoint(serverURL), bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	// hadron-cli#1234: --unlock is global, so `hadron api` carries it too.
	if keys, ok := memoryKeysFrom(ctx); ok {
		req.Header.Set(MemoryKeysHeader, keys.header)
	}
	if err := checkInitialSessionRequest(req); err != nil {
		return nil, exitcode.New(exitcode.Error, err)
	}
	// #394: `hadron api` is the one path that KNOWS whether a write was at
	// stake, so its transport failures name it outright rather than hedging.
	isMutation := DocumentHasMutation(query)

	if token != "" {
		rawCredentialSent(ctx) // cli#1624: diagnostics only; records the attempt, not transmission (cli#1759)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		if isCancelled(err) {
			return nil, cancelledError(err) // cli#3708
		}
		if f, ok := classifyTransport(err); ok {
			return nil, transportErrorWithCause(f, isMutation, err)
		}
		return nil, exitcode.New(exitcode.Error, err)
	}
	defer resp.Body.Close()
	// A partial body is still returned alongside the error, and the STATUS is
	// already known — so classify on the status first. A 401/404 whose body was
	// cut short is still the server refusing (it answered), and relabelling it
	// as retryable would contradict the 4xx rule this change exists to
	// establish (PR #415 review).
	body, readErr := io.ReadAll(resp.Body)
	// The body is printed verbatim; an echoed --unlock secret never is.
	body = redactUnlockSecrets(resp.StatusCode, body, memoryKeySecrets(req))
	// A non-200 whose body carries a typed GraphQL envelope is classified by
	// that extensions.code — parity with MapError's HTTPError branch
	// (#563/#576), which the curated path takes. The status mapping below is
	// the fallback for a truncated or code-less body. This REFINES the exit
	// code; it does not make a 4xx retryable — the #415 rule (a 4xx is the
	// server refusing, never transport) stands, because a truncated body does
	// not parse and falls straight through to the status.
	if resp.StatusCode >= 400 && resp.StatusCode < 500 {
		if code, ok := codeFromEnvelope(body); ok {
			return nil, exitcode.Newf(code, "HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(body))
		}
		if resp.StatusCode == 401 {
			return nil, exitcode.Newf(exitcode.AuthRequired, "HTTP 401: %s", bytes.TrimSpace(body))
		}
		return nil, exitcode.Newf(exitcode.Error, "HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(body))
	}
	if readErr != nil {
		if isCancelled(readErr) {
			return nil, cancelledError(readErr) // cli#3708: a cancel mid-body is not a dropped connection
		}
		// 2xx or 5xx with a truncated body: the answer is genuinely lost, so a
		// mutation's outcome is unknown.
		return nil, transportErrorWithCause(transportFailure{
			what:      "the connection dropped while reading the server's answer",
			retryHint: "retry shortly",
		}, isMutation, readErr)
	}
	if f, ok := transportStatus(resp.StatusCode, body); ok {
		return nil, transportError(f, isMutation)
	}
	if resp.StatusCode >= 400 {
		if code, ok := codeFromEnvelope(body); ok {
			return nil, exitcode.Newf(code, "HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(body))
		}
		return nil, exitcode.Newf(exitcode.Error, "HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(body))
	}

	result := &RawResult{Body: body}
	var envelope struct {
		Errors []rawError `json:"errors"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil {
		result.Errors = envelope.Errors
	}
	return result, nil
}

// codeFromEnvelope extracts an exit code from the first GraphQL error in a
// response body that carries a typed extensions.code. ok is false when the body
// does not parse or carries no code — a truncated body, or an HTML gateway page
// — so the caller falls back to the status. This is the raw path's half of the
// #563/#576 rule: the envelope code wins over the HTTP status, and both the
// curated (MapError) and raw (`hadron api`) paths now say so.
func codeFromEnvelope(body []byte) (int, bool) {
	var env struct {
		Errors []rawError `json:"errors"`
	}
	if json.Unmarshal(body, &env) == nil {
		for _, e := range env.Errors {
			if c, ok := e.Extensions["code"].(string); ok && c != "" {
				return codeForExtension(c), true
			}
		}
	}
	return 0, false
}

// Err returns a CodedError summarizing the first substantive GraphQL error,
// or nil when the response is error-free. A null error entry decodes to an
// empty rawError; it must not hide a later typed refusal.
func (r *RawResult) Err() error {
	if len(r.Errors) == 0 {
		return nil
	}
	for _, e := range r.Errors {
		message := e.Message
		name, _ := e.Extensions["code"].(string)
		if strings.TrimSpace(message) == "" && name == "" {
			continue
		}
		code := exitcode.Error
		if name != "" {
			code = codeForExtension(name)
		}
		if strings.TrimSpace(message) == "" {
			message = "GraphQL error: " + name
		}
		return exitcode.New(code, fmt.Errorf("%s", message))
	}
	return exitcode.Newf(exitcode.Error, "malformed GraphQL response: errors contained no substantive entry")
}
