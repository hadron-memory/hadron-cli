package team

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Khan/genqlient/graphql"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
	"github.com/hadron-memory/hadron-cli/internal/hostcred"
)

// cli#3603: readPlatform says "needs V1" for schema skew. A 5xx carrying the
// same validation-shaped envelope is not skew: it is a failed read, retried by
// a start like any other transient one, and the "needs V1" sentence is not said.
func TestReadPlatformA5xxValidationEnvelopeIsNotNeedsV1(t *testing.T) {
	const body = `{"errors":[{"message":"Cannot query field \"hostSetup\" on type \"Query\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	for _, tc := range []struct {
		status    int
		wantV1    bool
		wantExit  int
		wantTrans bool
	}{
		{503, false, exitcode.Error, true},
		{400, true, exitcode.Error, false}, // the guard against over-fixing: skew still says it
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(body))
		}))
		h := platformHost{entry: hostcred.Entry{HostID: "h1", AppID: "a1"}, client: graphql.NewClient(srv.URL, srv.Client())}
		_, err := readPlatform(context.Background(), h)
		srv.Close()
		if err == nil {
			t.Fatalf("%d: want an error", tc.status)
		}
		if got := strings.Contains(err.Error(), platformNeedsV1); got != tc.wantV1 {
			t.Errorf("%d: needs-V1 sentence = %v, want %v: %v", tc.status, got, tc.wantV1, err)
		}
		var transient errTransientStart
		if got := errors.As(err, &transient); got != tc.wantTrans {
			t.Errorf("%d: transient = %v, want %v: %v", tc.status, got, tc.wantTrans, err)
		}
		if got := exitcode.FromError(err); got != tc.wantExit {
			t.Errorf("%d: exit = %d, want %d: %v", tc.status, got, tc.wantExit, err)
		}
	}
}

// realGraphQLError is the raw error genqlient builds for a server answering
// status with body.
func realGraphQLError3603(t *testing.T, status int, body string) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	var data struct{}
	err := graphql.NewClient(srv.URL, srv.Client()).MakeRequest(context.Background(),
		&graphql.Request{OpName: "Probe", Query: "query Probe { __typename }"}, &graphql.Response{Data: &data})
	if err == nil {
		t.Fatal("want an error")
	}
	return err
}

// callWithSkewFallback falls back to the legacy document on schema skew only.
func TestCallWithSkewFallbackDoesNotFallBackOnA5xx3603(t *testing.T) {
	const body = `{"errors":[{"message":"Cannot query field \"relaunchAlarmMinutes\" on type \"AgentTaskStallSchedule\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	for _, tc := range []struct {
		status     int
		wantLegacy bool
	}{{503, false}, {400, true}} {
		raw := realGraphQLError3603(t, tc.status, body)
		legacyCalls := 0
		wantCalls := 0
		if tc.wantLegacy {
			wantCalls = 1
		}
		_, _, usedLegacy, err := callWithSkewFallback(
			func() (int, error) { return 0, raw },
			func() (int, error) { legacyCalls++; return 1, nil },
			false,
			func(e error) error { return e },
		)
		if usedLegacy != tc.wantLegacy || legacyCalls != wantCalls {
			t.Errorf("%d: legacy used = %v (calls %d), want %v", tc.status, usedLegacy, legacyCalls, tc.wantLegacy)
		}
		if !tc.wantLegacy && err == nil {
			t.Errorf("%d: the 5xx must be returned, not swallowed", tc.status)
		}
	}
}
