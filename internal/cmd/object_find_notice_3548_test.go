package cmd

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3548: command-level pins for `object find`'s old-server fallback and the hardening of a
// malformed successful response. #3491's notice and retry contract is unchanged.

const objectFindMissingResult3548 = "object find: server returned an invalid empty result"

type objectFindRun3548 struct {
	stdout, stderr string
	queries        []string
	variables      []json.RawMessage
	err            error
}

func (r objectFindRun3548) exit() int { return exitCodeFor(r.err) }

// runObjectFind3548 runs the real Cobra command against a stub that answers each request in turn
// (the last answer repeats, so a surplus request is counted, not hidden).
func runObjectFind3548(t *testing.T, answers ...string) objectFindRun3548 {
	t.Helper()
	if len(answers) == 0 {
		t.Fatal("runObjectFind3548 needs at least one answer")
	}
	var run objectFindRun3548
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string          `json:"query"`
			Variables json.RawMessage `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		mu.Lock()
		i := len(run.queries)
		run.queries = append(run.queries, req.Query)
		run.variables = append(run.variables, append(json.RawMessage(nil), req.Variables...))
		mu.Unlock()
		if i >= len(answers) {
			i = len(answers) - 1
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answers[i])
	}))
	t.Cleanup(srv.Close)
	f, out := testFactory(t)
	stderr := &strings.Builder{}
	f.IOStreams.ErrOut = stderr
	root := NewRootCmd(f)
	root.SetArgs([]string{"object", "find", "-m", "acme.com::market", "--type", "thing", "--where", `{"path":["x"],"eq":1}`, "--limit", "3", "--server", srv.URL})
	err := root.Execute()
	mu.Lock()
	defer mu.Unlock()
	run.err = err
	run.stdout, run.stderr = out.String(), stderr.String()
	return run
}

const (
	unknownFields3548 = `{"errors":[` +
		`{"message":"Cannot query field \"degraded\" on type \"ObjectList\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}},` +
		`{"message":"Cannot query field \"encryptedLeftOut\" on type \"ObjectList\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	oldServerRefusal3548 = `{"errors":[{"message":"Cannot query field \"degraded\" on type \"ObjectList\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	oldFormatResult3548  = `{"data":{"findObjects":{"objects":[{"id":"obj-1"}],"total":1}}}`
	nullResult3548       = `{"data":{"findObjects":null}}`
)

func TestObjectFindBothUnknownFieldsFallback3548(t *testing.T) {
	run := runObjectFind3548(t, unknownFields3548, oldFormatResult3548)
	if run.err != nil || run.stdout != "{\"id\":\"obj-1\"}\n\n1 shown, 1 total\n" || run.stderr != "" {
		t.Fatalf("stdout %q stderr %q err %v", run.stdout, run.stderr, run.err)
	}
	if len(run.queries) != 2 {
		t.Fatalf("requests = %d, want the current query plus exactly one legacy retry", len(run.queries))
	}
	if !reflect.DeepEqual(run.variables[0], run.variables[1]) {
		t.Errorf("variables differ: %s vs %s", run.variables[0], run.variables[1])
	}
	if !strings.Contains(run.queries[0], "degraded") || !strings.Contains(run.queries[0], "encryptedLeftOut") {
		t.Errorf("first document omits the notice fields: %s", run.queries[0])
	}
	if strings.Contains(run.queries[1], "degraded") || strings.Contains(run.queries[1], "encryptedLeftOut") {
		t.Errorf("legacy document still selects a new field: %s", run.queries[1])
	}
}

func TestObjectFindLegacyRetryError3548(t *testing.T) {
	run := runObjectFind3548(t, oldServerRefusal3548,
		`{"errors":[{"message":"fixture access denied","extensions":{"code":"FORBIDDEN"}}]}`)
	if run.err == nil || run.exit() != exitcode.Forbidden {
		t.Fatalf("exit = %d (%v), want %d", run.exit(), run.err, exitcode.Forbidden)
	}
	if !strings.Contains(run.err.Error(), "fixture access denied") {
		t.Errorf("the legacy refusal is lost: %v", run.err)
	}
	if run.stdout != "" {
		t.Errorf("stdout = %q, want none", run.stdout)
	}
	if len(run.queries) != 2 {
		t.Errorf("requests = %d, want exactly 2", len(run.queries))
	}
}

// A valid but empty collection is not the malformed case: it succeeds on both paths.
func TestObjectFindValidEmptyStillSucceeds3548(t *testing.T) {
	const empty = `{"data":{"findObjects":{"objects":[],"total":0}}}`
	for _, tc := range []struct {
		name     string
		answers  []string
		requests int
	}{
		{"current", []string{empty}, 1},
		{"legacy", []string{oldServerRefusal3548, empty}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := runObjectFind3548(t, tc.answers...)
			if run.err != nil || run.stdout != "\n0 shown, 0 total\n" || run.stderr != "" || len(run.queries) != tc.requests {
				t.Fatalf("stdout %q stderr %q err %v requests %d", run.stdout, run.stderr, run.err, len(run.queries))
			}
		})
	}
}

func TestObjectFindNullResult3548(t *testing.T) {
	for _, tc := range []struct {
		name     string
		answers  []string
		requests int
	}{
		{"current", []string{nullResult3548}, 1},
		{"legacy", []string{oldServerRefusal3548, nullResult3548}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := runObjectFind3548(t, tc.answers...)
			if run.exit() != exitcode.Error || run.err == nil || run.err.Error() != objectFindMissingResult3548 {
				t.Fatalf("exit %d, err %v; want exit %d with %q", run.exit(), run.err, exitcode.Error, objectFindMissingResult3548)
			}
			var coded *exitcode.CodedError
			if !errors.As(run.err, &coded) {
				t.Errorf("not a coded error: %T", run.err)
			}
			if run.stdout != "" || run.stderr != "" {
				t.Errorf("printed a result or notice: stdout %q stderr %q", run.stdout, run.stderr)
			}
			if len(run.queries) != tc.requests {
				t.Errorf("requests = %d, want %d", len(run.queries), tc.requests)
			}
		})
	}
}
