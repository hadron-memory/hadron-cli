package cmd

import (
	"crypto/sha256"
	"fmt"
	"testing"
)

// Output hashes and create raw variables captured on fresh main2c468727.
// Initially captured on29c58a0b; the three JSON hashes were re-pinned against
// standalone main after1553 added finishBy:null. Human hashes/inputs unchanged.
// The GraphQL document adds selections; unchanged inputs/output are the contract.
// get json re-pinned for cli#1565: task get --json gains clonedFrom and clones (every
// other hash, and the create variables, are unchanged).
// list json re-pinned for cli#2734: list --json becomes the agentTasksPage object
// {tasks,total,hasMore} — a deliberate contract change, not drift.
// The three JSON hashes re-pinned for cli#3109: every task --json gains the
// additive isProject key (the project marker rides the shared task-record
// read). Human hashes and the create variables are unchanged — an ordinary
// create still omits the key.
// cli#3585 adds finishWithChild to get only; other hashes remain unchanged.
// get re-pinned for cli#3612: task get gains the "end conditions:" line and the
// endConditions key (get only; the fixture carries none, so "none" and []).
func TestTaskMatching1549LegacyParity(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"create json", []string{"create", "example", "--json"}, "905a1c8268d19ba104c20fa87c13864d18653dad23147b771f59a112d29179e4"},
		{"create human", []string{"create", "example"}, "9f592f1fcb6e727886a55f1d0e9ca674b2d1c76a675e36c89429f2a7b661e6e0"},
		{"get json", []string{"get", "task1", "--json"}, "217f4899218757e67522ec7a0292da88957ce38b024df2945c4978f7be33a2e4"},
		{"get human", []string{"get", "task1"}, "5440c59e93dc22e979fb77cbda526ad1ea634c432b9c4a915e4316240467de24"},
		{"list json", []string{"list", "--json"}, "e4e6c740a2ea7625fbf4455e4f4e06648104703b88c9fbcf7c76c5420a19ddea"},
		{"list human", []string{"list"}, "71ace79388fbcf77328ea206f6955986da515ac3cba40f6eb95511fdebc59e66"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls, out, err := runTeamTask(t, taskResponses(), append([]string{"team", "task"}, tc.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(out)))
			if got != tc.want {
				t.Errorf("output sha256 %s", got)
			}
			for _, c := range *calls {
				if c.Op == "AgentTaskCreate" {
					if string(c.RawVars) != `{"input":{"appRef":"capp100000000000000000000","closeSessionWhenDone":null,"description":null,"parentTaskRef":null,"source":null,"startBy":null,"status":null,"tags":null,"title":"example"}}` {
						t.Fatalf("legacy variables changed: %s", c.RawVars)
					}
				}
			}
		})
	}
}
