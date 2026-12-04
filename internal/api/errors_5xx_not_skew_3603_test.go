package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Khan/genqlient/graphql"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3603: a 5xx is never schema skew. Driven through the real client, as
// transport_gateway_test.go does, so the error is the one genqlient builds.

const validationShapedBody = `{"errors":[{"message":"Cannot query field \"x\"","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`

// realClientError sends one probe query to a server answering status+body and
// returns the raw error the client built.
func realClientError(t *testing.T, status int, body string) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(srv.URL, "", nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	var data struct{}
	rawErr := client.MakeRequest(context.Background(),
		&graphql.Request{OpName: "Probe", Query: "query Probe { __typename }"},
		&graphql.Response{Data: &data})
	if rawErr == nil {
		t.Fatal("the server answered with an error status; the client must report it")
	}
	return rawErr
}

func TestA5xxValidationEnvelopeIsNotSchemaSkew(t *testing.T) {
	for _, status := range []int{500, 502, 503, 504} {
		raw := realClientError(t, status, validationShapedBody)
		if IsSchemaSkew(raw) {
			t.Errorf("%d: IsSchemaSkew must be false for a 5xx", status)
		}
		mapped := MapError(raw)
		if strings.Contains(mapped.Error(), "out of sync") {
			t.Errorf("%d: a 5xx must not be reported as schema skew: %v", status, mapped)
		}
		if got := exitcode.FromError(mapped); got != exitcode.Error {
			t.Errorf("%d: exit = %d, want %d (Error): a 5xx is not the caller's fault", status, got, exitcode.Error)
		}
		if mapped.Error() != `Cannot query field "x"` {
			t.Errorf("%d: text = %q, want the server's own message", status, mapped.Error())
		}
	}
}

// The same message with no code still counts as skew-shaped ("Cannot query
// field"), and is still not skew on a 5xx.
func TestA5xxCannotQueryFieldWithoutCodeIsNotSchemaSkew(t *testing.T) {
	raw := realClientError(t, 503, `{"errors":[{"message":"Cannot query field \"x\""}]}`)
	if IsSchemaSkew(raw) {
		t.Error("IsSchemaSkew must be false for a 5xx")
	}
	mapped := MapError(raw)
	if strings.Contains(mapped.Error(), "out of sync") || exitcode.FromError(mapped) != exitcode.Error {
		t.Errorf("want exit %d without the skew sentence, got %d: %v", exitcode.Error, exitcode.FromError(mapped), mapped)
	}
}

// The over-fix guard: the same body at 400 is still skew.
func TestA400ValidationEnvelopeIsStillSchemaSkew(t *testing.T) {
	raw := realClientError(t, 400, validationShapedBody)
	if !IsSchemaSkew(raw) {
		t.Error("IsSchemaSkew must stay true at 400")
	}
	mapped := MapError(raw)
	if !strings.Contains(mapped.Error(), "out of sync") {
		t.Errorf("a 400 validation failure keeps the skew sentence: %v", mapped)
	}
	if got := exitcode.FromError(mapped); got != exitcode.Usage {
		t.Errorf("exit = %d, want %d (Usage)", got, exitcode.Usage)
	}
}

// An internal fault keeps its own class (#898) on a 5xx.
func TestA5xxInternalFaultKeepsItsClass(t *testing.T) {
	raw := realClientError(t, 500, `{"errors":[{"message":"boom","extensions":{"code":"INTERNAL_SERVER_ERROR"}}]}`)
	if IsSchemaSkew(raw) {
		t.Error("not skew")
	}
	if got := exitcode.FromError(MapError(raw)); got != exitcode.Error {
		t.Errorf("exit = %d, want %d", got, exitcode.Error)
	}
}

// Both signals on a 5xx: the internal-fault class must survive the new guard.
func TestA5xxInternalFaultWithValidationMessageKeepsItsClass(t *testing.T) {
	raw := realClientError(t, 500, `{"errors":[{"message":"Cannot query field \"x\"","extensions":{"code":"INTERNAL_SERVER_ERROR"}}]}`)
	mapped := MapError(raw)
	if got := exitcode.FromError(mapped); got != exitcode.Error {
		t.Errorf("exit = %d, want %d: %v", got, exitcode.Error, mapped)
	}
	if ServerCodeOf(raw) != "INTERNAL_SERVER_ERROR" {
		t.Errorf("server code lost: %q", ServerCodeOf(raw))
	}
}

// The code alone (message without "Cannot query field") is skew-shaped at 400
// and not skew at 5xx.
func TestValidationCodeWithoutMessageIsSkewOnly4xx(t *testing.T) {
	const body = `{"errors":[{"message":"bad","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	if !IsSchemaSkew(realClientError(t, 400, body)) {
		t.Error("code-only at 400 must be skew")
	}
	raw := realClientError(t, 503, body)
	if IsSchemaSkew(raw) {
		t.Error("code-only at 503 must not be skew")
	}
	if got := exitcode.FromError(MapError(raw)); got != exitcode.Error {
		t.Errorf("exit = %d, want %d", got, exitcode.Error)
	}
}

// A 5xx envelope carrying a validation error and FEDERATION_NOT_SUPPORTED is
// still the server failing: exit 1, not the federation Usage mapping.
func TestA5xxValidationPlusFederationEnvelopeExits1(t *testing.T) {
	raw := realClientError(t, 503, `{"errors":[{"message":"Cannot query field \"x\"","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}},{"message":"fed","extensions":{"code":"FEDERATION_NOT_SUPPORTED"}}]}`)
	if got := exitcode.FromError(MapError(raw)); got != exitcode.Error {
		t.Errorf("exit = %d, want %d", got, exitcode.Error)
	}
}

// Every caller-blaming typed code that shares a 5xx envelope with a
// validation-shaped error still exits 1; the same pair at 400 keeps its
// typed mapping (never exit 1).
func TestA5xxValidationPlusTypedCodeExits1(t *testing.T) {
	for _, tc := range []struct {
		extra   string
		want400 int
	}{
		{`{"message":"x","extensions":{"code":"TASK_RUN_SETTINGS_INVALID","reason":"BAD_VALUE"}}`, exitcode.Usage},
		{`{"message":"x","extensions":{"code":"ROLE_GOVERNED","kind":"comment"}}`, exitcode.Usage},
		{`{"message":"x","extensions":{"code":"RUN_AGENT_REQUIRED"}}`, exitcode.Usage},
		{`{"message":"x","extensions":{"code":"TICKER_ON_SHORT_LIVED"}}`, codeForExtension("TICKER_ON_SHORT_LIVED")},
		{`{"message":"x","extensions":{"code":"FEDERATION_NOT_SUPPORTED"}}`, exitcode.Usage},
	} {
		extra := tc.extra
		body := `{"errors":[{"message":"Cannot query field \"x\"","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}},` + extra + `]}`
		if got := exitcode.FromError(MapError(realClientError(t, 503, body))); got != exitcode.Error {
			t.Errorf("503 with %s: exit = %d, want %d", extra, got, exitcode.Error)
		}
		if got := exitcode.FromError(MapError(realClientError(t, 400, body))); got != tc.want400 {
			t.Errorf("400 with %s: exit = %d, want the typed mapping %d", extra, got, tc.want400)
		}
	}
}

// Validation-shaped + INTERNAL_SERVER_ERROR + a typed caller-blaming code on a
// 5xx: the internal-fault class (exit 1, request id) wins, in either order.
func TestA5xxValidationInternalFaultAndTypedCodeKeepsInternalFault(t *testing.T) {
	val := `{"message":"Cannot query field \"x\"","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}`
	internal := `{"message":"boom","extensions":{"code":"INTERNAL_SERVER_ERROR","requestId":"req-3603"}}`
	fed := `{"message":"x","extensions":{"code":"FEDERATION_NOT_SUPPORTED"}}`
	for _, order := range []string{val + "," + internal + "," + fed, fed + "," + internal + "," + val, internal + "," + fed + "," + val} {
		raw := realClientError(t, 503, `{"errors":[`+order+`]}`)
		mapped := MapError(raw)
		if got := exitcode.FromError(mapped); got != exitcode.Error {
			t.Errorf("exit = %d, want %d: %v", got, exitcode.Error, mapped)
		}
		if !strings.Contains(mapped.Error(), "req-3603") {
			t.Errorf("internal-fault request id lost: %v", mapped)
		}
	}
}
