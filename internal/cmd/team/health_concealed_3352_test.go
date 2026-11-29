package team

import (
	"strings"
	"testing"
	"time"

	"github.com/hadron-memory/hadron-cli/internal/contextsize"
)

// hadron-cli#3352: the real server conceals a variable-coercion failure as
// `Invalid GraphQL variable input.` (BAD_USER_INPUT, no path, no field name), so
// the #2063 fallback keyed on the field name never ran against it. The sweep must
// still store terminal health, without the context pair, in one resend.
func TestHealth3352ConcealedCoercionStillStoresTerminalHealth(t *testing.T) {
	old := healthContextMeasurer
	defer func() { healthContextMeasurer = old }()
	healthContextMeasurer = func(_ *contextsize.Measurer, _ string, _ []string, _ contextsize.Roots) *contextsize.Measurement {
		return &contextsize.Measurement{Tokens: 100, MeasuredAt: time.Date(2026, 10, 31, 1, 0, 0, 0, time.UTC)}
	}
	out, n, sent, err := health1181RunFixture(t, "CONCEALED", 0, true, "", health2063Idle, `{"hostId":"own"}`)
	if err != nil || n != 2 {
		t.Fatalf("err=%v writes=%d (want one concealed refusal then one store)", err, n)
	}
	rep := health2063Report(t, sent)
	if _, ok := rep["contextTokens"]; ok {
		t.Fatalf("resend still carries the pair: %v", rep)
	}
	if _, ok := rep["contextMeasuredAt"]; ok || strings.Contains(out, "contextTokens") {
		t.Fatalf("resend/receipt still carries the pair: %v %s", rep, out)
	}
}

// A concealed answer to a batch that carries no pair says nothing about the pair:
// it is not resent, and the error is surfaced.
func TestHealth3352ConcealedCoercionWithoutThePairIsNotResent(t *testing.T) {
	old := healthContextMeasurer
	defer func() { healthContextMeasurer = old }()
	healthContextMeasurer = func(_ *contextsize.Measurer, _ string, _ []string, _ contextsize.Roots) *contextsize.Measurement {
		return nil
	}
	_, n, _, err := health1181RunFixture(t, "CONCEALED_ALWAYS", 0, true, "", health2063Idle, `{"hostId":"own"}`)
	if err == nil || n != 1 {
		t.Fatalf("err=%v writes=%d (an unmeasured batch must not be resent)", err, n)
	}
}

// A resend that is concealed again is surfaced, never resent a third time.
func TestHealth3352ConcealedTwiceIsSentTwiceAtMost(t *testing.T) {
	old := healthContextMeasurer
	defer func() { healthContextMeasurer = old }()
	healthContextMeasurer = func(_ *contextsize.Measurer, _ string, _ []string, _ contextsize.Roots) *contextsize.Measurement {
		return &contextsize.Measurement{Tokens: 100, MeasuredAt: time.Date(2026, 10, 31, 1, 0, 0, 0, time.UTC)}
	}
	_, n, _, err := health1181RunFixture(t, "CONCEALED_ALWAYS", 0, true, "", health2063Idle, `{"hostId":"own"}`)
	if err == nil || n != 2 {
		t.Fatalf("err=%v writes=%d (want exactly two attempts then the error)", err, n)
	}
}
