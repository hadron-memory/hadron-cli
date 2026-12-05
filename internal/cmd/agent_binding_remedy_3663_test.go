package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmd/team"
	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

func TestAgentSubscriptionUnusableBindingRemedy3663(t *testing.T) {
	for op, args := range writes3599() {
		for _, kind := range []string{"corrupt", "other-server"} {
			t.Run(op+"/"+kind, func(t *testing.T) {
				writeTeamBinding(t)
				srv, calls := attnServer(t, subResponses3599(true, false))
				setTeamBindingServer(t, srv.URL)
				if kind == "corrupt" {
					if err := os.WriteFile(filepath.Join(os.Getenv(team.GitDirEnv), "hadron-team-session.json"), []byte("{bad"), 0600); err != nil {
						t.Fatal(err)
					}
				} else {
					rewriteBinding1592(t, func(b map[string]any) { b["server"] = "https://other.invalid" })
				}
				f, _ := testFactory(t)
				root := NewRootCmd(f)
				root.SetArgs(append([]string{"--server", srv.URL, "agent", "ticker-subscriptions"}, args...))
				err := root.Execute()
				if exitCodeFor(err) != exitcode.Usage || len(*calls) != 0 {
					t.Fatalf("err=%v calls=%v", err, opsOf2631(calls))
				}
				message := err.Error()
				if (!strings.Contains(message, "outside") || !strings.Contains(message, "bound worktree")) || strings.Contains(message, "binding's server and App") {
					t.Fatalf("wrong remedy: %s", message)
				}
			})
		}
	}
}
