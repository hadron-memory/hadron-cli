package team

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/api"
)

// hadron-cli#2980: the host's fresh "task finished" read. One agentTasksPage query
// with the host key (no worker session), for this worker's PENDING and STARTED
// tasks; any failure or an answer row outside those states is an error, never
// "no open task".

func openTasksServer(t *testing.T, status int, body string, seen *map[string]any) *hostServer {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.SessionHeader) != "" {
			t.Error("worker attribution leaked into a host-key read")
		}
		var req struct {
			OperationName string
			Query         string
			Variables     map[string]any
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req.OperationName != "HostWorkerOpenTasks" {
			t.Errorf("operation %q", req.OperationName)
		}
		if seen != nil {
			*seen = req.Variables
			(*seen)["__query"] = req.Query
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	client, err := api.NewClient(srv.URL, "private-test-key", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	return &hostServer{client: client, app: "app-ref", serverURL: srv.URL}
}

func TestOpenTasksAsksForThisWorkersPendingAndStartedTasks2980(t *testing.T) {
	var vars map[string]any
	s := openTasksServer(t, 200, `{"data":{"agentTasksPage":{"total":0,"items":[]}}}`, &vars)
	open, err := s.OpenTasks(api.WithSession(context.Background(), "caller-session"), "app-id", "w-1")
	if err != nil || open {
		t.Fatalf("open=%v err=%v, want no open task", open, err)
	}
	if vars["appRef"] != "app-id" || vars["worker"] != "w-1" {
		t.Fatalf("variables = %+v", vars)
	}
	q, _ := vars["__query"].(string)
	for _, want := range []string{"agentTasksPage(", "assignee: {worker:$worker}", "status: [PENDING,STARTED]", "limit: 1", "total"} {
		if !strings.Contains(q, want) {
			t.Errorf("the query must carry %q:\n%s", want, q)
		}
	}
}

func TestOpenTasksSeesAnOpenTask2980(t *testing.T) {
	for _, st := range []string{"PENDING", "STARTED"} {
		s := openTasksServer(t, 200, `{"data":{"agentTasksPage":{"total":2,"items":[{"id":"t2","status":"`+st+`"}]}}}`, nil)
		open, err := s.OpenTasks(context.Background(), "app-id", "w-1")
		if err != nil || !open {
			t.Fatalf("%s: open=%v err=%v, want an open task", st, open, err)
		}
	}
}

func TestOpenTasksUnknownIsNeverNoOpenTask2980(t *testing.T) {
	// Each malformed answer is valid in every way but one, and the error names
	// the branch that refused it (cli#3445 BLIND F1: a wrong-key body only ever
	// reached the null-page branch).
	for name, tc := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"refused":        {200, `{"errors":[{"message":"the app is not shown to this key","extensions":{"code":"APP_NOT_FOUND"}}],"data":null}`, "the app is not shown to this key"},
		"server error":   {500, `{"errors":[{"message":"boom"}]}`, "returned error 500"},
		"null page":      {200, `{"data":{"agentTasksPage":null}}`, "no page"},
		"count, no item": {200, `{"data":{"agentTasksPage":{"total":1,"items":[]}}}`, "disagree"},
		"item, no count": {200, `{"data":{"agentTasksPage":{"total":0,"items":[{"id":"t1","status":"PENDING"}]}}}`, "disagree"},
		"negative count": {200, `{"data":{"agentTasksPage":{"total":-1,"items":[]}}}`, "disagree"},
		"finished item":  {200, `{"data":{"agentTasksPage":{"total":1,"items":[{"id":"t1","status":"FINISHED"}]}}}`, "not pending or started"},
		"cancelled item": {200, `{"data":{"agentTasksPage":{"total":1,"items":[{"id":"t1","status":"CANCELLED"}]}}}`, "not pending or started"},
	} {
		s := openTasksServer(t, tc.status, tc.body, nil)
		open, err := s.OpenTasks(context.Background(), "app-id", "w-1")
		if err == nil {
			t.Errorf("%s: open=%v with no error; an unknown answer must stop nothing", name, open)
			continue
		}
		if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: refused by the wrong branch: %v (want %q)", name, err, tc.want)
		}
		// cli#3449: the server's refusal is told apart by its code too.
		if code := api.ServerCodeOf(err); (name == "refused") != (code == "APP_NOT_FOUND") {
			t.Errorf("%s: server code %q", name, code)
		}
	}
	s := openTasksServer(t, 200, `{"data":{"agentTasksPage":{"total":0,"items":[]}}}`, nil)
	if _, err := s.OpenTasks(context.Background(), "", "w-1"); err == nil {
		t.Error("an empty App must be refused before any request")
	}
}
