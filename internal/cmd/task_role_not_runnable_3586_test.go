package cmd

import (
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3586 — hadron-server#5489 refuses a task-family role (task, task.*) on a
// node that is not runnable with the typed code TASK_ROLE_NOT_RUNNABLE. It is the
// caller's own input, which it fixes, so it exits Usage (2) like
// GRANT_VALUES_INVALID, and the server's fixed sentence (it names neither node
// type nor role) reaches the caller unchanged. The envelope is rebuilt from the
// server's message, not captured live.
const taskRoleNotRunnableMessage = "A task-family role (task, task.*) is allowed only on a runnable node: set isRunnable true, or give the node another role."

func TestTaskRoleNotRunnableExits(t *testing.T) {
	cases := []struct {
		name string
		op   string
		args []string
	}{
		{"node add --role", "CreateNode", []string{"node", "add", "-m", "acme.com::kb", "--loc", "a:b", "--name", "X", "--role", "task"}},
		{"node add --role --runnable=false", "CreateNode", []string{"node", "add", "-m", "acme.com::kb", "--loc", "a:b", "--name", "X", "--role", "task.build", "--runnable=false"}},
		{"node update --role", "UpdateNode", []string{"node", "update", nodeURN, "--role", "task"}},
		{"node update --role --runnable=false", "UpdateNode", []string{"node", "update", nodeURN, "--role", "task", "--runnable=false"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			gql, _ := captureGraphQLFunc(t, func(op string) string {
				switch op {
				case tc.op:
					calls++
					return includeRefusalJSON("TASK_ROLE_NOT_RUNNABLE", taskRoleNotRunnableMessage)
				case "ResolveUrn":
					return resolveNodeJSON
				case "GetNode":
					return `{"data":{"node":` + nodeDetailJSON + `}}`
				}
				return `{"errors":[{"message":"unexpected operation ` + op + `"}]}`
			})
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			root.SetArgs(append(tc.args, "--server", gql.URL))
			err := root.Execute()
			if got := exitCodeFor(err); got != exitcode.Usage {
				t.Fatalf("TASK_ROLE_NOT_RUNNABLE must exit %d, got %d (%v)", exitcode.Usage, got, err)
			}
			if !strings.Contains(err.Error(), taskRoleNotRunnableMessage) {
				t.Errorf("the server's sentence must survive whole: %v", err)
			}
			if strings.Contains(err.Error(), "\n") {
				t.Errorf("the refusal must print as one line: %q", err.Error())
			}
			if calls != 1 {
				t.Errorf("%s must be sent exactly once, got %d", tc.op, calls)
			}
		})
	}
}
