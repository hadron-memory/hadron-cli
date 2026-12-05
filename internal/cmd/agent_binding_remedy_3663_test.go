package cmd

import (
	"context"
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
				if !strings.Contains(message, ". Run it outside the bound worktree") || strings.Contains(message, "binding's server and App") || strings.Contains(message, "start a new session") {
					t.Fatalf("wrong remedy: %s", message)
				}
			})
		}
	}
}

func TestOtherWriteGuardKeepsItsRemedy3663(t *testing.T) {
	writeTeamBinding(t)
	rewriteBinding1592(t, func(b map[string]any) { b["server"] = "https://other.invalid" })
	f, _ := testFactory(t)
	_, err := team.WorkerWriteSession(f)(context.Background())
	if exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), "Run it against the binding's server and App, or drop --as-worker to act as yourself") {
		t.Fatalf("other guard changed: %v", err)
	}
}

func TestOtherSessionGuardKeepsUnreadableBindingText3663(t *testing.T) {
	dir := teamGitDir(t)
	if err := os.WriteFile(filepath.Join(dir, "hadron-team-session.json"), []byte("{bad"), 0600); err != nil {
		t.Fatal(err)
	}
	f, _ := testFactory(t)
	_, err := team.WorkerSessionIfBound(f)(context.Background())
	if exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), "so the reveal cannot tell whether it is a worker's; nothing was sent") || strings.Contains(err.Error(), "outside the bound worktree") {
		t.Fatalf("other guard changed: %v", err)
	}
}

func TestPersonOnlyStrictResolverDoesNotSuggestBinding3663(t *testing.T) {
	teamGitDir(t)
	f, _ := testFactory(t)
	f.WorkerSessionIfBound = team.WorkerWriteSession(f)
	_, err := f.ResolveWorkerSessionIfBoundForPersonOnly(context.Background(), "this write", "run it outside the bound worktree to act as yourself")
	if exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), "no binding") || strings.Contains(err.Error(), "Retry here") || strings.Contains(err.Error(), "Start a session") {
		t.Fatalf("unexpected remedy: %v", err)
	}
}

func TestPersonOnlyStrictResolverNamesMissingBinding3663(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*testing.T)
		want  string
	}{
		{"no-worktree", func(t *testing.T) { t.Setenv(team.GitDirEnv, ""); t.Chdir(t.TempDir()) }, "no worktree"},
		{"no-binding", func(t *testing.T) { teamGitDir(t) }, "no binding"},
		{"corrupt", func(t *testing.T) {
			dir := teamGitDir(t)
			if err := os.WriteFile(filepath.Join(dir, "hadron-team-session.json"), []byte("{bad"), 0600); err != nil {
				t.Fatal(err)
			}
		}, "cannot read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup(t)
			f, _ := testFactory(t)
			f.WorkerSessionIfBound = team.WorkerWriteSession(f)
			_, err := f.ResolveWorkerSessionIfBoundForPersonOnly(context.Background(), "this write", "run it outside the bound worktree to act as yourself")
			if exitCodeFor(err) != exitcode.Usage || !strings.Contains(strings.ToLower(err.Error()), tc.want) || strings.Contains(err.Error(), "start a new session") || strings.Contains(err.Error(), "binding's server and App") || ((tc.name == "no-worktree" || tc.name == "no-binding") && strings.Contains(err.Error(), "Retry")) {
				t.Fatalf("unexpected %s error: %v", tc.name, err)
			}
		})
	}
}

func TestModelGroupDeleteUnusableBindingRemedy3663(t *testing.T) {
	dir := teamGitDir(t)
	if err := os.WriteFile(filepath.Join(dir, "hadron-team-session.json"), []byte("{bad"), 0600); err != nil {
		t.Fatal(err)
	}
	srv, calls := attnServer(t, subResponses3599(true, false))
	f, _ := testFactory(t)
	root := NewRootCmd(f)
	root.SetArgs([]string{"--server", srv.URL, "agent", "model-group", "delete", "hrn:agent:example.com:test", "group", "--yes"})
	err := root.Execute()
	if exitCodeFor(err) != exitcode.Usage || len(*calls) != 0 || !strings.Contains(err.Error(), "outside a bound worktree") || strings.Contains(err.Error(), "start a new session") {
		t.Fatalf("err=%v calls=%v", err, opsOf2631(calls))
	}
}
