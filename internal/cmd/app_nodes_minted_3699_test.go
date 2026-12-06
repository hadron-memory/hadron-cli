package cmd

import (
	"fmt"
	"strings"
	"testing"
)

func TestAppNodesMinted3699Wire(t *testing.T) {
	for _, tc := range []struct {
		name    string
		flags   []string
		want    any
		present bool
	}{
		{"omitted", nil, nil, false}, {"omitted alongside filter", []string{"--prefix", "x"}, nil, false},
		{"true", []string{"--minted"}, true, true}, {"explicit true", []string{"--minted=true"}, true, true}, {"false", []string{"--minted=false", "--prefix", "x"}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, calls := captureGraphQL(t, map[string]string{"AppNodesPage": emptyAppPage1642})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			args := append([]string{"app", "nodes", "acme.com:team", "--limit", "3", "--offset", "6", "--json", "--server", srv.URL}, tc.flags...)
			root.SetArgs(args)
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			vars, ok := varsOf(t, calls, "AppNodesPage")
			if !ok {
				t.Fatal("no AppNodesPage request")
			}
			filter, _ := vars["filter"].(map[string]any)
			got, present := filter["minted"]
			if present != tc.present || (present && got != tc.want) {
				t.Fatalf("wire=%v; minted want %v present=%v", vars, tc.want, tc.present)
			}
			if vars["limit"] != float64(3) || vars["offset"] != float64(6) {
				t.Fatalf("paging changed: %v", vars)
			}
		})
	}
}

func TestAppNodesMinted3699Refusals(t *testing.T) {
	for _, tc := range []struct {
		code string
		exit int
	}{{"BAD_USER_INPUT", 2}, {"NOT_FOUND", 4}, {"FORBIDDEN", 8}} {
		t.Run(tc.code, func(t *testing.T) {
			response := fmt.Sprintf(`{"errors":[{"message":"server refusal marker","extensions":{"code":%q}}]}`, tc.code)
			srv, calls := captureGraphQL(t, map[string]string{"AppNodesPage": response})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"app", "nodes", "acme.com:team", "--minted=false", "--server", srv.URL})
			err := root.Execute()
			if err == nil || renderError(f, err) != tc.exit || !strings.Contains(err.Error(), "server refusal marker") {
				t.Fatalf("err=%v, want exit %d and server message", err, tc.exit)
			}
			vars, ok := varsOf(t, calls, "AppNodesPage")
			if !ok || vars["filter"].(map[string]any)["minted"] != false {
				t.Fatalf("wire=%v", vars)
			}
		})
	}
}

func TestAppNodesMinted3699Malformed(t *testing.T) {
	srv, calls := captureGraphQL(t, map[string]string{})
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"app", "nodes", "acme.com:team", "--minted=maybe", "--server", srv.URL})
	err := root.Execute()
	if err == nil || renderError(f, err) != 2 {
		t.Fatalf("want usage exit 2, got %v", err)
	}
	if _, ok := varsOf(t, calls, "AppNodesPage"); ok {
		t.Fatal("malformed flag sent a request")
	}
}
