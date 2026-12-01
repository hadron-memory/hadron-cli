package api

import (
	"errors"
	"strings"
	"testing"

	"github.com/vektah/gqlparser/v2/gqlerror"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

func runFieldRejection(field string) *gqlerror.Error {
	return &gqlerror.Error{
		Message:    `Cannot query field "` + field + `" on type "AppRun".`,
		Extensions: map[string]any{"code": "GRAPHQL_VALIDATION_FAILED"},
	}
}

// cli#1428 C1 (Holger's P3 ruling): a server older than hadron-server#2439
// rejects the whole run read; the CLI says what minimum it needs instead of
// surfacing the raw validator text, and has no fallback.
func TestMapRunReadErrorNamesMinimumServer1428(t *testing.T) {
	old := gqlerror.List{
		runFieldRejection("failureReason"),
		runFieldRejection("costMicroCents"),
		runFieldRejection("correctedCostMicroCents"),
		runFieldRejection("budgetActionsInitial"),
		runFieldRejection("budgetTokensInitial"),
	}
	err := MapRunReadError(old)
	if err == nil {
		t.Fatal("expected an error")
	}
	if got := exitcode.FromError(err); got != exitcode.Error {
		t.Fatalf("exit code = %d, want %d", got, exitcode.Error)
	}
	msg := err.Error()
	for _, want := range []string{"hadron-server#2439", "older", "upgrade"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
	if strings.Contains(msg, "Cannot query field") {
		t.Errorf("message must not echo the raw validator text: %q", msg)
	}
	if !errors.Is(err, error(old)) && !errors.As(err, new(gqlerror.List)) {
		t.Error("the original error chain must stay reachable")
	}
}

func TestMapRunReadErrorLeavesOtherFailuresAlone1428(t *testing.T) {
	cases := map[string]error{
		"other field":  gqlerror.List{runFieldRejection("somethingElse")},
		"mixed":        gqlerror.List{runFieldRejection("failureReason"), {Message: "boom", Extensions: map[string]any{"code": "FORBIDDEN"}}},
		"not a schema": gqlerror.List{{Message: "run not found", Extensions: map[string]any{"code": "NOT_FOUND"}}},
		"transport":    errors.New("dial tcp: connection refused"),
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			got := MapRunReadError(in)
			want := MapError(in)
			if got.Error() != want.Error() || exitcode.FromError(got) != exitcode.FromError(want) {
				t.Fatalf("got %v (%d), want MapError's %v (%d)", got, exitcode.FromError(got), want, exitcode.FromError(want))
			}
			if strings.Contains(got.Error(), "hadron-server#2439") {
				t.Fatal("an unrelated failure must not blame the server version")
			}
		})
	}
	if MapRunReadError(nil) != nil {
		t.Fatal("nil stays nil")
	}
}
