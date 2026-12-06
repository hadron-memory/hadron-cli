package cmd

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

func TestAppNodesContentScope3698(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flags []string
		want  string
	}{
		{"omitted", nil, ""}, {"omitted with another filter", []string{"--prefix", "task"}, ""},
		{"content", []string{"--content-scope", "content"}, "CONTENT"}, {"comments", []string{"--content-scope", "comments"}, "COMMENTS"},
		{"comments with prefix", []string{"--content-scope", "comments", "--prefix", "tasks:"}, "COMMENTS"}, {"all", []string{"--content-scope", "all"}, "ALL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, calls := captureGraphQL(t, map[string]string{"AppNodesPage": `{"data":{"appNodesPage":{"items":[],"total":0,"hasMore":false}}}`})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			args := []string{"app", "nodes", appNodesRef1626, "--server", srv.URL}
			root.SetArgs(append(args, tc.flags...))
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			vars, ok := varsOf(t, calls, "AppNodesPage")
			if !ok {
				t.Fatal("no request")
			}
			filter, _ := vars["filter"].(map[string]any)
			got, present := filter["contentScope"]
			if present != (tc.want != "") || (present && got != tc.want) {
				t.Fatalf("filter=%v want %q", filter, tc.want)
			}
		})
	}
}

func TestAppNodesContentScopeInvalid3698(t *testing.T) {
	for _, value := range []string{"", "ALL", "bogus"} {
		t.Run(fmt.Sprintf("value=%q", value), func(t *testing.T) {
			srv, calls := captureGraphQL(t, map[string]string{})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"app", "nodes", appNodesRef1626, "--server", srv.URL, "--content-scope", value})
			err := root.Execute()
			if exitCodeFor(err) != exitcode.Usage || len(calls) != 0 {
				t.Fatalf("error=%v requests=%v", err, calls)
			}
			for _, v := range []string{"content", "comments", "all"} {
				if !strings.Contains(err.Error(), v) {
					t.Fatalf("missing allowed value %q: %v", v, err)
				}
			}
		})
	}
}

func TestAppNodesContentScopeRefusal3698(t *testing.T) {
	for _, tc := range []struct {
		code string
		exit int
	}{{"BAD_USER_INPUT", 2}, {"NOT_FOUND", 4}, {"FORBIDDEN", 8}} {
		t.Run(tc.code, func(t *testing.T) {
			response := fmt.Sprintf(`{"errors":[{"message":"scope refused exactly","extensions":{"code":%q}}]}`, tc.code)
			var first string
			for _, flags := range [][]string{nil, {"--content-scope", "comments"}} {
				srv, _ := captureGraphQL(t, map[string]string{"AppNodesPage": response})
				f, _ := testFactory(t)
				root := NewRootCmd(f)
				root.SetArgs(append([]string{"app", "nodes", appNodesRef1626, "--server", srv.URL}, flags...))
				err := root.Execute()
				if exitCodeFor(err) != tc.exit {
					t.Fatalf("exit=%d err=%v", exitCodeFor(err), err)
				}
				if first == "" {
					first = err.Error()
				} else if err.Error() != first {
					t.Fatalf("error changed: %q vs %q", first, err.Error())
				}
			}
		})
	}
}

func TestAppNodesContentScopeSynopsis3698(t *testing.T) {
	b, err := os.ReadFile("agentic/agentic-usage.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "hadron app nodes <app-ref>") {
			if !strings.Contains(line, "[--content-scope <content|comments|all>]") {
				t.Fatalf("missing content scope: %s", line)
			}
			return
		}
	}
	t.Fatal("app nodes synopsis missing")
}

func TestAppNodesContentScopeWithMinted3698(t *testing.T) {
	for _, value := range []string{"true", "false"} {
		t.Run(value, func(t *testing.T) {
			srv, calls := captureGraphQL(t, map[string]string{"AppNodesPage": `{"data":{"appNodesPage":{"items":[],"total":0,"hasMore":false}}}`})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs([]string{"app", "nodes", appNodesRef1626, "--server", srv.URL, "--content-scope=comments", "--minted=" + value})
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			vars, ok := varsOf(t, calls, "AppNodesPage")
			if !ok {
				t.Fatal("no request")
			}
			filter, _ := vars["filter"].(map[string]any)
			if filter["contentScope"] != "COMMENTS" || filter["minted"] != (value == "true") {
				t.Fatalf("filter=%v", filter)
			}
		})
	}
}
