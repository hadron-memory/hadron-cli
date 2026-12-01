package api

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/vektah/gqlparser/v2/gqlerror"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

func runFieldRejection(field string) *gqlerror.Error {
	return runFieldRejectionOn(field, "AppRun")
}

func runFieldRejectionOn(field, typ string) *gqlerror.Error {
	return &gqlerror.Error{
		Message:    `Cannot query field "` + field + `" on type "` + typ + `".`,
		Extensions: map[string]any{"code": "GRAPHQL_VALIDATION_FAILED"},
	}
}

// cli#1428 C1 (Holger's P3 ruling): a server older than hadron-server#2439
// rejects the whole run read; the CLI says what minimum it needs instead of
// surfacing the raw validator text, and has no fallback.
func TestMapAppRunFieldsErrorNamesMinimumServer1428(t *testing.T) {
	old := gqlerror.List{
		runFieldRejection("failureReason"),
		runFieldRejection("costMicroCents"),
		runFieldRejection("correctedCostMicroCents"),
		runFieldRejection("budgetActionsInitial"),
		runFieldRejection("budgetTokensInitial"),
	}
	_, shape := WithGraphQLErrorShape(context.Background())
	err := MapAppRunFieldsError(old, shape)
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
	var got gqlerror.List
	if !errors.As(err, &got) || len(got) != len(old) || got[0].Message != old[0].Message {
		t.Errorf("the original error list must stay reachable, got %v", got)
	}
}

func TestMapAppRunFieldsErrorLeavesOtherFailuresAlone1428(t *testing.T) {
	cases := map[string]error{
		"other field":    gqlerror.List{runFieldRejection("somethingElse")},
		"other type":     gqlerror.List{runFieldRejectionOn("costMicroCents", "OtherType")},
		"one other type": gqlerror.List{runFieldRejection("failureReason"), runFieldRejectionOn("costMicroCents", "OtherType")},
		"mixed":          gqlerror.List{runFieldRejection("failureReason"), {Message: "boom", Extensions: map[string]any{"code": "FORBIDDEN"}}},
		"not a schema":   gqlerror.List{{Message: "run not found", Extensions: map[string]any{"code": "NOT_FOUND"}}},
		"transport":      errors.New("dial tcp: connection refused"),
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			got := MapAppRunFieldsError(in, nil)
			want := MapError(in)
			if got.Error() != want.Error() || exitcode.FromError(got) != exitcode.FromError(want) {
				t.Fatalf("got %v (%d), want MapError's %v (%d)", got, exitcode.FromError(got), want, exitcode.FromError(want))
			}
			if strings.Contains(got.Error(), "hadron-server#2439") {
				t.Fatal("an unrelated failure must not blame the server version")
			}
		})
	}
	if MapAppRunFieldsError(nil, nil) != nil {
		t.Fatal("nil stays nil")
	}
}

// The client strips null entries before a mapper sees the list; an envelope
// that carried one was not wholly validation refusals (cli#1428 local F1).
func TestMapAppRunFieldsErrorRefusesAnEnvelopeThatHadANull1428(t *testing.T) {
	ctx, shape := WithGraphQLErrorShape(context.Background())
	recordGraphQLErrorShape(ctx, gqlerror.List{nil, runFieldRejection("failureReason")})
	in := gqlerror.List{runFieldRejection("failureReason")}
	got := MapAppRunFieldsError(in, shape)
	if strings.Contains(got.Error(), "hadron-server#2439") {
		t.Fatalf("a null-carrying envelope must not be diagnosed as an old server: %v", got)
	}
	if got.Error() != MapError(in).Error() {
		t.Fatalf("got %v, want MapError's %v", got, MapError(in))
	}
}
