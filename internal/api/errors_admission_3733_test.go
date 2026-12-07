package api

import (
	"errors"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3733: the server's other /graphql admission refusals (query bytes, depth
// and cost, the token cap) get their own sentence and exit 2, beside #3732's
// selection cap. Each is a request-size refusal, never version skew.

// tokenCapMessage is the text a real server (hadron-server e25f9e2f, graphql-js
// 16.13.1, GRAPHQL_MAX_TOKENS=10) returned to QA, typo included ("more that").
// tokenCapMessageFixed is the same text with the typo corrected, kept so an
// upstream fix still matches. Both are Go constants copied from observed
// output: this test documents what the CLI matches, it cannot detect upstream
// drift (it never runs graphql-js). A different reword sends the token-cap leg
// back to the server's own message at exit 1, the accepted risk stated in the PR.
const (
	tokenCapMessage      = "Syntax Error: Document contains more that 10 tokens. Parsing aborted."
	tokenCapMessageFixed = "Syntax Error: Document contains more than 10 tokens. Parsing aborted."
)

const (
	queryBytesBody    = `{"errors":[{"message":"Query is too large.","extensions":{"code":"QUERY_TOO_LARGE","limit":"bytes","max":100000}}]}`
	depthBody         = `{"errors":[{"message":"Query is too complex.","extensions":{"code":"QUERY_TOO_COMPLEX","limit":"depth","max":12}}]}`
	costBody          = `{"errors":[{"message":"Query is too complex.","extensions":{"code":"QUERY_TOO_COMPLEX","limit":"cost","max":5000}}]}`
	tokenCapBody      = `{"errors":[{"message":"` + tokenCapMessage + `","extensions":{"code":"GRAPHQL_PARSE_FAILED"}}]}`
	tokenCapFixedBody = `{"errors":[{"message":"` + tokenCapMessageFixed + `","extensions":{"code":"GRAPHQL_PARSE_FAILED"}}]}`
	syntaxBody        = `{"errors":[{"message":"Syntax Error: Expected Name, found <EOF>.","extensions":{"code":"GRAPHQL_PARSE_FAILED"}}]}`
)

func TestAdmissionRefusalsHaveTheirOwnSentence3733(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		code   string
		want   []string
	}{
		{"query bytes", 413, queryBytesBody, "QUERY_TOO_LARGE", []string{
			"the server refused this request as too large", "query size limit 100000 bytes", "QUERY_TOO_LARGE",
			"not a CLI/server version mismatch", "report the command", "(server said: Query is too large.)"}},
		{"depth", 400, depthBody, "QUERY_TOO_COMPLEX", []string{
			"the server refused this request as too complex", "its depth limit, max 12", "QUERY_TOO_COMPLEX",
			"not a CLI/server version mismatch", "Split it", "(server said: Query is too complex.)"}},
		{"cost", 400, costBody, "QUERY_TOO_COMPLEX", []string{
			"the server refused this request as too complex", "its cost limit, max 5000", "QUERY_TOO_COMPLEX",
			"Split it"}},
		{"token cap (graphql-js spelling)", 400, tokenCapBody, "GRAPHQL_PARSE_FAILED", []string{
			"the server refused this request as too long", "its token limit", "GRAPHQL_PARSE_FAILED",
			"not a CLI/server version mismatch or a syntax error", "report the command", "(server said: " + tokenCapMessage + ")"}},
		{"token cap (typo corrected upstream)", 400, tokenCapFixedBody, "GRAPHQL_PARSE_FAILED", []string{
			"the server refused this request as too long", "its token limit", "(server said: " + tokenCapMessageFixed + ")"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw := realClientError(t, c.status, c.body)
			if IsSchemaSkew(raw) {
				t.Error("an admission refusal is not schema skew")
			}
			mapped := MapErrorKeepingCode(raw)
			text := mapped.Error()
			if strings.Contains(text, "out of sync") {
				t.Fatalf("must not be reported as version skew: %v", mapped)
			}
			for _, w := range c.want {
				if !strings.Contains(text, w) {
					t.Errorf("message missing %q: %v", w, text)
				}
			}
			if got := exitcode.FromError(mapped); got != exitcode.Usage {
				t.Errorf("exit = %d, want %d (Usage)", got, exitcode.Usage)
			}
			if got := ServerCodeOf(raw); got != c.code {
				t.Fatalf("fixture lost its code: %q", got)
			}
			var coded interface{ ServerCode() string }
			// MapError, not MapErrorKeepingCode: most commands call it, and the
			// code must ride on the error itself for --json serverCode.
			plain := MapError(raw)
			if !errors.As(plain, &coded) || coded.ServerCode() != c.code {
				t.Errorf("serverCode must stay %s on the mapped error: %v", c.code, plain)
			}
		})
	}
}

// Without extensions the limit is simply not named; the sentence still stands.
func TestAdmissionRefusalWithoutExtensionsOmitsTheLimit3733(t *testing.T) {
	raw := realClientError(t, 413, `{"errors":[{"message":"too big","extensions":{"code":"QUERY_TOO_LARGE"}}]}`)
	text := MapError(raw).Error()
	if !strings.Contains(text, "the server refused this request as too large (QUERY_TOO_LARGE)") {
		t.Errorf("want the bare code in the parenthesis: %v", text)
	}
	if strings.Contains(text, "limit") && strings.Contains(text, "bytes") {
		t.Errorf("no limit may be invented: %v", text)
	}
}

// The guards: a plain syntax error is untouched, a 5xx stays a server failure
// (cli#3603), and #3732's selection mapping is unchanged.
func TestAdmissionMappingLeavesOtherRefusalsAlone3733(t *testing.T) {
	syn := MapError(realClientError(t, 400, syntaxBody))
	if syn.Error() != "Syntax Error: Expected Name, found <EOF>." || exitcode.FromError(syn) != exitcode.Error {
		t.Errorf("a plain syntax error must keep today's output and exit 1: %q exit %d", syn, exitcode.FromError(syn))
	}
	// The exit is whatever it is on main: the `_TOO_LARGE` suffix rule gives
	// bytes 2 at any status; this change adds no mapping on a 5xx.
	for _, status := range []int{500, 502} {
		for _, c := range []struct {
			body string
			exit int
		}{{queryBytesBody, exitcode.Usage}, {depthBody, exitcode.Error}, {tokenCapBody, exitcode.Error}} {
			mapped := MapError(realClientError(t, status, c.body))
			if strings.Contains(mapped.Error(), "refused this request") {
				t.Errorf("%d: a 5xx is a server failure, not a refusal: %v", status, mapped)
			}
			if got := exitcode.FromError(mapped); got != c.exit {
				t.Errorf("%d: exit = %d, want %d (unchanged from main)", status, got, c.exit)
			}
		}
	}
	sel := MapError(realClientError(t, 400, selectionLimitBody))
	if !strings.Contains(sel.Error(), "GRAPHQL_MAX_SELECTIONS") || exitcode.FromError(sel) != exitcode.Usage {
		t.Errorf("#3732's selection mapping changed: %v", sel)
	}
}
