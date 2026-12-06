package cmd

import (
	"fmt"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/api/gen"
)

func TestAppNodesApprovalState3697(t *testing.T) {
	for _, state := range gen.AllNodeApprovalState {
		t.Run(string(state), func(t *testing.T) {
			srv, calls := captureGraphQL(t, map[string]string{"AppNodesPage": `{"data":{"appNodesPage":{"items":[],"total":0,"hasMore":false}}}`})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"app", "nodes", "acme.com:team", "--server", srv.URL, "--approval-state", strings.ToLower(string(state)), "--prefix", "tasks:", "--json"})
			if err := root.Execute(); err != nil {
				t.Fatalf("valid state %s: %v", state, err)
			}
			vars, ok := varsOf(t, calls, "AppNodesPage")
			if !ok {
				t.Fatal("no request")
			}
			filter, ok := vars["filter"].(map[string]any)
			if !ok || filter["approvalState"] != string(state) || filter["locPrefix"] != "tasks:" {
				t.Fatalf("filter: %#v", vars)
			}
		})
	}
}

func TestAppNodesApprovalStateInvalid3697(t *testing.T) {
	for _, value := range []string{"", "invalid"} {
		t.Run(fmt.Sprintf("value=%q", value), func(t *testing.T) {
			srv, calls := captureGraphQL(t, nil)
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"app", "nodes", "acme.com:team", "--server", srv.URL, "--approval-state", value})
			err := root.Execute()
			if exitCodeFor(err) != 2 {
				t.Fatalf("exit %d: %v", exitCodeFor(err), err)
			}
			for _, state := range gen.AllNodeApprovalState {
				if !strings.Contains(err.Error(), string(state)) {
					t.Errorf("missing allowed %s: %v", state, err)
				}
			}
			if _, ok := varsOf(t, calls, "AppNodesPage"); ok {
				t.Fatal("invalid filter reached server")
			}
		})
	}
}

func TestAppNodesApprovalStateServerRefusals3697(t *testing.T) {
	for _, tc := range []struct {
		code string
		exit int
	}{{"BAD_USER_INPUT", 2}, {"NOT_FOUND", 4}, {"FORBIDDEN", 8}} {
		t.Run(tc.code, func(t *testing.T) {
			msg := "server refusal preserved"
			srv, calls := captureGraphQL(t, map[string]string{"AppNodesPage": `{"errors":[{"message":"` + msg + `","extensions":{"code":"` + tc.code + `"}}]}`})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"app", "nodes", "acme.com:team", "--server", srv.URL, "--approval-state", "approved"})
			err := root.Execute()
			if exitCodeFor(err) != tc.exit || !strings.Contains(err.Error(), msg) {
				t.Fatalf("exit %d err %v", exitCodeFor(err), err)
			}
			if _, ok := varsOf(t, calls, "AppNodesPage"); !ok {
				t.Fatal("no request")
			}
		})
	}
}

func TestAppNodesApprovalStateOmitted3697(t *testing.T) {
	srv, calls := captureGraphQL(t, map[string]string{"AppNodesPage": `{"data":{"appNodesPage":{"items":[],"total":0,"hasMore":false}}}`})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"app", "nodes", "acme.com:team", "--server", srv.URL, "--prefix", "tasks:"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	vars, ok := varsOf(t, calls, "AppNodesPage")
	if !ok {
		t.Fatal("no request")
	}
	filter, ok := vars["filter"].(map[string]any)
	if !ok {
		t.Fatalf("filter missing: %v", vars)
	}
	if _, present := filter["approvalState"]; present {
		t.Fatalf("omitted approvalState sent: %v", filter)
	}
}
