package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func operationName3403(t *testing.T, r *http.Request) string {
	t.Helper()
	var body struct {
		OperationName string `json:"operationName"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Errorf("decode request: %v", err)
	}
	return body.OperationName
}

// cli#3403 item 2: the partial-failure note belongs to the run that wrote the
// home. A command object that is executed again must not carry it over.
func TestAgentUpdate3403ReusedCommandPrintsNoStaleHomeNote(t *testing.T) {
	var homeCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		op := operationName3403(t, r)
		// First run: the home write succeeds and the rest is refused. Second
		// run: the home write itself is refused, so nothing was set.
		if op == "SetAgentDefaultChatHome" && homeCalls.Add(1) == 1 {
			_, _ = w.Write([]byte(`{"data":{"updateAgent":` + agentWithHome3335(`"PERSONAL"`) + `}}`))
			return
		}
		_, _ = w.Write([]byte(`{"errors":[{"message":"boom","extensions":{"code":"FORBIDDEN"}}],"data":null}`))
	}))
	defer srv.Close()

	f, _ := testFactory(t)
	errOut := f.IOStreams.ErrOut.(*strings.Builder)
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", srv.URL, "agent", "update", "agt1", "--default-chat-home", "PERSONAL", "--name", "Renamed"})
	const note = "default chat home was already set"

	if err := root.Execute(); err == nil || !strings.Contains(errOut.String(), note) {
		t.Fatalf("first run must fail and name the partial write: %v\n%s", err, errOut.String())
	}
	errOut.Reset()
	if err := root.Execute(); err == nil {
		t.Fatal("second run must fail")
	}
	if got := homeCalls.Load(); got != 2 {
		t.Fatalf("home writes attempted = %d, want 2", got)
	}
	if strings.Contains(errOut.String(), note) {
		t.Fatalf("second run set nothing, yet says it did:\n%s", errOut.String())
	}
}
