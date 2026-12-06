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
			baseline, _ := testFactory(t)
			baselineRoot := NewRootCmd(baseline)
			baselineRoot.SetArgs([]string{"app", "nodes", "acme.com:team", "--server", srv.URL})
			baselineErr := baselineRoot.Execute()
			if baselineErr == nil || err.Error() != baselineErr.Error() {
				t.Fatalf("refusal changed: got %v, baseline %v", err, baselineErr)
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

func TestAppNodesApprovalStateSynopsis3697(t *testing.T) {
	for _, line := range strings.Split(string(readContract(t)), "\n") {
		if strings.HasPrefix(line, "hadron app nodes ") {
			if !strings.Contains(line, "[--approval-state <state>]") || !strings.Contains(line, "server excludes comments") {
				t.Fatalf("missing flag or comment exclusion: %s", line)
			}
			f, _ := testFactory(t)
			command, _, err := NewRootCmd(f).Find([]string{"app", "nodes"})
			if err != nil || command.Flags().Lookup("approval-state") == nil {
				t.Fatalf("synopsis flag missing in command: %v", err)
			}
			return
		}
	}
	t.Fatal("app nodes synopsis missing")
}

func TestAppNodesApprovalStateWithMinted3697(t *testing.T) {
	for _, minted := range []bool{true, false} {
		t.Run(fmt.Sprint(minted), func(t *testing.T) {
			srv, calls := captureGraphQL(t, map[string]string{"AppNodesPage": `{"data":{"appNodesPage":{"items":[],"total":0,"hasMore":false}}}`})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"app", "nodes", "acme.com:team", "--server", srv.URL, "--approval-state", "approved", fmt.Sprintf("--minted=%t", minted)})
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			vars, ok := varsOf(t, calls, "AppNodesPage")
			if !ok {
				t.Fatal("no request")
			}
			filter, ok := vars["filter"].(map[string]any)
			if !ok || filter["approvalState"] != "APPROVED" || filter["minted"] != minted {
				t.Fatalf("combined filter: %#v", vars)
			}
		})
	}
}

func TestAppNodesApprovalStateWithContentScope3697(t *testing.T) {
	for _, scope := range []string{"content", "comments", "all"} {
		t.Run(scope, func(t *testing.T) {
			srv, calls := captureGraphQL(t, map[string]string{"AppNodesPage": `{"data":{"appNodesPage":{"items":[],"total":0,"hasMore":false}}}`})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"app", "nodes", "acme.com:team", "--server", srv.URL, "--approval-state", "approved", "--content-scope", scope})
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			vars, ok := varsOf(t, calls, "AppNodesPage")
			if !ok {
				t.Fatal("no request")
			}
			filter, ok := vars["filter"].(map[string]any)
			if !ok || filter["approvalState"] != "APPROVED" || filter["contentScope"] != strings.ToUpper(scope) {
				t.Fatalf("combined filter: %#v", vars)
			}
		})
	}
}
