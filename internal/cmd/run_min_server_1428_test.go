package cmd

import (
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#1428 C1 (Holger's P3 ruling): every command that selects AppRunFields
// answers a pre-#2439 server's validation refusal with the minimum-server
// message, not the raw validator text, and makes exactly one request (no
// fallback query).
func TestRunCommandsNameMinimumServer1428(t *testing.T) {
	const rejected = `{"errors":[` +
		`{"message":"Cannot query field \"failureReason\" on type \"AppRun\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}},` +
		`{"message":"Cannot query field \"costMicroCents\" on type \"AppRun\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}]}`
	cases := []struct {
		name string
		op   string
		args []string
	}{
		{"get", "AppRun", []string{"run", "get", "run1"}},
		{"list", "AppRuns", []string{"run", "list", "--app", "acme.com:ops"}},
		{"latest", "LatestAppRun", []string{"run", "latest", "acme.com:ops"}},
		{"cancel", "CancelAppRun", []string{"run", "cancel", "run1", "--yes"}},
		{"trigger", "TriggerAppRun", []string{"run", "trigger", "--app", "acme.com:ops", "--entry", "hrn:node:acme.com:ops:tasks:x"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gql, _ := captureGraphQL(t, map[string]string{c.op: rejected})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SilenceErrors, root.SilenceUsage = true, true
			root.SetArgs(append(c.args, "--server", gql.URL))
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
		})
	}
}
