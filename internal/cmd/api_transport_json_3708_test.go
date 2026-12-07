package cmd

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"testing"
)

type rtFunc3708 func(*http.Request) (*http.Response, error)

func (f rtFunc3708) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// envelope3708 is the exact bytes `hadron api --json` prints for a failure
// (indented, trailing newline).
func envelope3708(code int, msg string) string {
	return "{\n  \"error\": {\n    \"code\": " + strconv.Itoa(code) + ",\n    \"message\": \"" + msg + "\"\n  }\n}\n"
}

// runAPIFailure3708 runs `hadron api --json <doc>` against a transport that
// fails with err, and returns the rendered stdout and the exit code.
func runAPIFailure3708(t *testing.T, doc string, err error) (string, int) {
	t.Helper()
	f, out := testFactory(t)
	f.HTTPClient = &http.Client{Transport: rtFunc3708(func(*http.Request) (*http.Response, error) { return nil, err })}
	args := []string{"api", "--json", doc, "--server", "https://srv.example"}
	root := NewRootCmd(f)
	root.SetArgs(args)
	runErr := root.Execute()
	if runErr == nil {
		t.Fatal("the transport failure must fail the command")
	}
	code := renderFailure(f, args, runErr)
	return out.String(), code
}

// cli#3708: `hadron api --json` renders a non-cancellation transport failure
// byte-for-byte as it did before #3696 (message, code, exit), on a query and a
// mutation; a cancellation is the one intended change.
func TestAPITransportFailureJSONGolden3708(t *testing.T) {
	const reach = "could not reach the server (check the network and `hadron config get server`)"
	netFail := &url.Error{Op: "Post", URL: "https://srv.example/graphql", Err: errors.New("dial tcp: connection refused")}
	cancel := &url.Error{Op: "Post", URL: "https://srv.example/graphql", Err: context.Canceled}
	for _, tc := range []struct {
		name, doc string
		err       error
		want      string
		exit      int
	}{
		{"query", "query { __typename }", netFail,
			envelope3708(7, reach), 7},
		{"mutation", "mutation { x }", netFail,
			envelope3708(7, reach+". This was a MUTATION: it may or may not have been applied — verify the current state before retrying"), 7},
		{"query cancelled", "query { __typename }", cancel,
			envelope3708(1, "request canceled"), 1},
		{"mutation cancelled", "mutation { x }", cancel,
			envelope3708(1, "request canceled"), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, exit := runAPIFailure3708(t, tc.doc, tc.err)
			if got != tc.want {
				t.Errorf("envelope changed:\n got %q\nwant %q", got, tc.want)
			}
			if exit != tc.exit {
				t.Errorf("exit = %d, want %d", exit, tc.exit)
			}
		})
	}
}
