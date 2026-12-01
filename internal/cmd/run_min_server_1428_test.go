package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

const (
	appRunRejectedFailureReason = `{"message":"Cannot query field \"failureReason\" on type \"AppRun\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}`
	appRunRejectedCost          = `{"message":"Cannot query field \"costMicroCents\" on type \"AppRun\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}`
)

// runRejectingServer answers every GraphQL request with body (HTTP 200) and
// counts them, recording each request's operationName (cli#3529);
// /capabilities is answered as a server with every switch off.
func runRejectingServer(t *testing.T, body string) (*httptest.Server, *atomic.Int32, func() []string) {
	t.Helper()
	var n atomic.Int32
	var mu sync.Mutex
	var ops []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/capabilities" {
			_, _ = w.Write([]byte(`{"capabilities":[]}`))
			return
		}
		var req struct {
			OperationName string `json:"operationName"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("undecodable request body: %v", err)
		}
		n.Add(1)
		mu.Lock()
		ops = append(ops, req.OperationName)
		mu.Unlock()
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &n, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), ops...)
	}
}

var runCommands1428 = []struct {
	name              string
	wantOperationName string // the GraphQL operation the command must send (cli#3529)
	args              []string
}{
	{"get", "AppRun", []string{"run", "get", "run1"}},
	{"list", "AppRuns", []string{"run", "list", "--app", "acme.com:ops"}},
	{"latest", "LatestAppRun", []string{"run", "latest", "acme.com:ops"}},
	{"cancel", "CancelAppRun", []string{"run", "cancel", "run1", "--yes"}},
	{"trigger", "TriggerAppRun", []string{"run", "trigger", "--app", "acme.com:ops", "--entry", "hrn:node:acme.com:ops:tasks:x"}},
}

// cli#1428 C1 (Holger's P3 ruling): every command that selects AppRunFields
// answers a pre-#2439 server's validation refusal with the minimum-server
// message, not the raw validator text, writes nothing to stdout, and makes
// exactly one request (no fallback query).
func TestRunCommandsNameMinimumServer1428(t *testing.T) {
	for _, c := range runCommands1428 {
		t.Run(c.name, func(t *testing.T) {
			srv, n, ops := runRejectingServer(t, `{"errors":[`+appRunRejectedFailureReason+`,`+appRunRejectedCost+`]}`)
			f, out := testFactory(t)
			root := NewRootCmd(f)
			root.SilenceErrors, root.SilenceUsage = true, true
			root.SetArgs(append(append([]string{}, c.args...), "--server", srv.URL))
			err := root.Execute()
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), "hadron-server#2439") || strings.Contains(err.Error(), "Cannot query field") {
				t.Fatalf("want the minimum-server message, got: %v", err)
			}
			if got := exitCodeFor(err); got != exitcode.Error {
				t.Fatalf("exit code = %d, want %d", got, exitcode.Error)
			}
			if out.String() != "" {
				t.Fatalf("stdout must be empty, got %q", out.String())
			}
			if got := n.Load(); got != 1 {
				t.Fatalf("made %d GraphQL requests, want exactly 1 (no fallback)", got)
			}
			if got := ops(); len(got) != 1 || got[0] != c.wantOperationName {
				t.Fatalf("sent operations %v, want [%s]", got, c.wantOperationName)
			}
		})
	}
}

// cli#1428 local F1: an envelope that carried a null entry beside the
// refusal was not wholly validation refusals; the client strips the null, and
// the command must still not claim an old server.
func TestRunCommandsDoNotDiagnoseAnEnvelopeWithANull1428(t *testing.T) {
	for _, c := range runCommands1428 {
		t.Run(c.name, func(t *testing.T) {
			srv, _, _ := runRejectingServer(t, `{"errors":[null,`+appRunRejectedFailureReason+`]}`)
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SilenceErrors, root.SilenceUsage = true, true
			root.SetArgs(append(append([]string{}, c.args...), "--server", srv.URL))
			err := root.Execute()
			if err == nil {
				t.Fatal("expected an error")
			}
			if strings.Contains(err.Error(), "hadron-server#2439") {
				t.Fatalf("a null-carrying envelope must not be diagnosed as an old server: %v", err)
			}
		})
	}
}
