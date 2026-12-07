package api

import (
	"errors"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3732: Apollo's maxRecursiveSelections refusal is a request-size refusal,
// not CLI/server version skew. The server sends it as HTTP 400 with
// GRAPHQL_VALIDATION_FAILED and no code of its own, so it is recognised by its
// message. The text below is the wording recorded from Apollo, kept verbatim so
// a deliberate change to the match is a visible edit here. It is a fixture: it
// proves compatibility with the recorded wording and cannot itself detect an
// upstream reword; that needs a live check against the server (QA's repro).
const selectionLimitMessage = `Operation "NodeBatch" recursively requests too many selections.`

const selectionLimitBody = `{"errors":[{"message":"Operation \"NodeBatch\" recursively requests too many selections.","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`

func TestSelectionLimitRefusalIsNotSchemaSkew3732(t *testing.T) {
	raw := realClientError(t, 400, selectionLimitBody)
	if IsSchemaSkew(raw) {
		t.Error("a selection-limit refusal is not schema skew")
	}
	mapped := MapErrorKeepingCode(raw)
	text := mapped.Error()
	if strings.Contains(text, "out of sync") {
		t.Fatalf("must not be reported as version skew: %v", mapped)
	}
	for _, want := range []string{
		"the server refused this request as too large",
		"GRAPHQL_MAX_SELECTIONS",
		"this is not a CLI/server version mismatch",
		"report the command",
		"(server said: " + selectionLimitMessage + ")",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("message missing %q: %v", want, text)
		}
	}
	if got := exitcode.FromError(mapped); got != exitcode.Usage {
		t.Errorf("exit = %d, want %d (Usage)", got, exitcode.Usage)
	}
	if got := ServerCodeOf(raw); got != "GRAPHQL_VALIDATION_FAILED" {
		t.Fatalf("fixture lost its code: %q", got)
	}
	var coded interface{ ServerCode() string }
	if !errors.As(mapped, &coded) || coded.ServerCode() != "GRAPHQL_VALIDATION_FAILED" {
		t.Errorf("serverCode must stay GRAPHQL_VALIDATION_FAILED on the mapped error: %v", mapped)
	}
}

// The over-fix guards: a true skew still maps to skew, and a validation-shaped
// 5xx (even with the selections text) is still a server failure (cli#3603).
func TestSelectionLimitDoesNotDisturbSkewOr5xx3732(t *testing.T) {
	skew := MapError(realClientError(t, 400, validationShapedBody))
	if !strings.Contains(skew.Error(), "out of sync") {
		t.Errorf("Cannot query field at 400 must stay skew: %v", skew)
	}
	for _, status := range []int{500, 502} {
		raw := realClientError(t, status, selectionLimitBody)
		if IsSchemaSkew(raw) {
			t.Errorf("%d: IsSchemaSkew must be false for a 5xx", status)
		}
		mapped := MapError(raw)
		if strings.Contains(mapped.Error(), "out of sync") || strings.Contains(mapped.Error(), "refused this request as too large") {
			t.Errorf("%d: a 5xx is a server failure, not a refusal: %v", status, mapped)
		}
		if got := exitcode.FromError(mapped); got != exitcode.Error {
			t.Errorf("%d: exit = %d, want %d", status, got, exitcode.Error)
		}
	}
}

// The server's explanation must be the selection-limit error's own message,
// not whichever validation error happens to come first in the envelope.
func TestSelectionLimitQuotesItsOwnMessage3732(t *testing.T) {
	body := `{"errors":[{"message":"Variable \"$x\" got invalid value","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}},` +
		`{"message":"Operation \"NodeBatch\" recursively requests too many selections.","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	text := MapError(realClientError(t, 400, body)).Error()
	if !strings.Contains(text, "(server said: "+selectionLimitMessage+")") {
		t.Errorf("must quote the selection-limit message: %v", text)
	}
	if strings.Contains(text, "got invalid value") {
		t.Errorf("must not quote an unrelated error: %v", text)
	}
}

// QA F1: the --json envelope reads serverCode off the error MapError returns,
// and most commands call MapError, not MapErrorKeepingCode. The code must be
// on the plain MapError result. (The task-command mapper path is covered by
// QA's run on team task list, not by this unit test.)
func TestSelectionLimitKeepsServerCodeFromPlainMapError3732(t *testing.T) {
	mapped := MapError(realClientError(t, 400, selectionLimitBody))
	var coded interface{ ServerCode() string }
	if !errors.As(mapped, &coded) || coded.ServerCode() != "GRAPHQL_VALIDATION_FAILED" {
		t.Fatalf("plain MapError must carry serverCode GRAPHQL_VALIDATION_FAILED: %v", mapped)
	}
	if got := exitcode.FromError(mapped); got != exitcode.Usage {
		t.Errorf("exit = %d, want %d", got, exitcode.Usage)
	}
}

// Local delta P2: in a mixed envelope the serverCode must be the matching
// error's own code, not the first coded error's.
func TestSelectionLimitServerCodeIsTheMatchingErrors3732(t *testing.T) {
	body := `{"errors":[{"message":"other","extensions":{"code":"OTHER_FAILURE"}},` +
		`{"message":"Operation \"NodeBatch\" recursively requests too many selections.","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	mapped := MapError(realClientError(t, 400, body))
	var coded interface{ ServerCode() string }
	if !errors.As(mapped, &coded) || coded.ServerCode() != "GRAPHQL_VALIDATION_FAILED" {
		t.Fatalf("serverCode must be the selection-limit error's own code: %v", mapped)
	}
	if got := MapErrorKeepingCode(realClientError(t, 400, body)); !errors.As(got, &coded) || coded.ServerCode() != "GRAPHQL_VALIDATION_FAILED" {
		t.Fatalf("MapErrorKeepingCode must agree: %v", got)
	}
}
