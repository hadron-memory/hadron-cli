package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

func wrapped3708(err error) error {
	return &url.Error{Op: "Post", URL: "http://x.invalid/graphql", Err: err}
}

// cli#3708: a cancelled request is not a transport failure; a deadline is.
func TestClassifyTransportCancelVsDeadline3708(t *testing.T) {
	for name, err := range map[string]error{
		"bare cancel":    context.Canceled,
		"wrapped cancel": wrapped3708(context.Canceled),
	} {
		if f, ok := classifyTransport(err); ok {
			t.Errorf("%s classified as transport: %q", name, f.what)
		}
	}
	for name, err := range map[string]error{
		"bare deadline":    context.DeadlineExceeded,
		"wrapped deadline": wrapped3708(context.DeadlineExceeded),
	} {
		f, ok := classifyTransport(err)
		if !ok || !strings.Contains(f.what, "timed out") {
			t.Errorf("%s must stay a timeout, got %q ok=%v", name, f.what, ok)
		}
	}
}

func TestMapErrorCancel3708(t *testing.T) {
	for name, err := range map[string]error{
		"bare":    context.Canceled,
		"wrapped": wrapped3708(context.Canceled),
	} {
		got := MapError(err)
		if got.Error() != "request canceled" {
			t.Errorf("%s: message = %q", name, got.Error())
		}
		if exitcode.FromError(got) != exitcode.Error {
			t.Errorf("%s: exit = %d, want %d", name, exitcode.FromError(got), exitcode.Error)
		}
		if !errors.Is(got, context.Canceled) {
			t.Errorf("%s: cause lost", name)
		}
	}
	for name, err := range map[string]error{
		"bare":    context.DeadlineExceeded,
		"wrapped": wrapped3708(context.DeadlineExceeded),
	} {
		got := MapError(err)
		if exitcode.FromError(got) != exitcode.Unavailable || !strings.Contains(got.Error(), "timed out") {
			t.Errorf("deadline %s: exit=%d msg=%q", name, exitcode.FromError(got), got.Error())
		}
	}
}

func TestRawGraphQLCancel3708(t *testing.T) {
	for _, cause := range []struct {
		name string
		err  error
	}{{"bare", context.Canceled}, {"wrapped", wrapped3708(context.Canceled)}} {
		client := &http.Client{Transport: roundTripFunc3696(func(*http.Request) (*http.Response, error) { return nil, cause.err })}
		for _, q := range []string{"query { __typename }", "mutation { x }"} {
			_, err := RawGraphQL(context.Background(), "https://srv.example", "", q, nil, client)
			if err == nil || err.Error() != "request canceled" {
				t.Fatalf("%s %q: message = %v", cause.name, q, err)
			}
			if exitcode.FromError(err) != exitcode.Error {
				t.Fatalf("%s %q: exit = %d", cause.name, q, exitcode.FromError(err))
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("%s %q: cause lost", cause.name, q)
			}
		}
	}
	// A deadline stays a timeout, exit 7, with the mutation sentence on a mutation.
	client := &http.Client{Transport: roundTripFunc3696(func(*http.Request) (*http.Response, error) {
		return nil, wrapped3708(context.DeadlineExceeded)
	})}
	_, err := RawGraphQL(context.Background(), "https://srv.example", "", "mutation { x }", nil, client)
	if exitcode.FromError(err) != exitcode.Unavailable || !strings.Contains(err.Error(), "timed out") || !strings.Contains(err.Error(), "MUTATION") {
		t.Fatalf("deadline: exit=%d err=%v", exitcode.FromError(err), err)
	}
}

// A cancellation while the 2xx/5xx body is being read is a cancel too (LOCAL
// P2 on #3719); a deadline there keeps the dropped-connection class.
func TestRawGraphQLBodyReadCancel3708(t *testing.T) {
	for _, status := range []int{200, 503} {
		for _, q := range []string{"query { __typename }", "mutation { x }"} {
			for name, cause := range map[string]error{"bare": context.Canceled, "wrapped": wrapped3708(context.Canceled)} {
				client := &http.Client{Transport: roundTripFunc3696(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: status, Body: &errReader3707{err: cause}, Header: http.Header{}}, nil
				})}
				_, err := RawGraphQL(context.Background(), "https://srv.example", "", q, nil, client)
				if err == nil || err.Error() != "request canceled" || exitcode.FromError(err) != exitcode.Error || !errors.Is(err, context.Canceled) {
					t.Fatalf("%d %s %q: exit=%d err=%v", status, name, q, exitcode.FromError(err), err)
				}
			}
		}
	}
	client := &http.Client{Transport: roundTripFunc3696(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: &errReader3707{err: context.DeadlineExceeded}, Header: http.Header{}}, nil
	})}
	_, err := RawGraphQL(context.Background(), "https://srv.example", "", "mutation { x }", nil, client)
	if exitcode.FromError(err) != exitcode.Unavailable || !strings.Contains(err.Error(), "dropped") {
		t.Fatalf("deadline mid-body: exit=%d err=%v", exitcode.FromError(err), err)
	}
}
