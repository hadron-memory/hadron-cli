package cmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/exitcode"
)

// cli#3693: a binding snapshot that cannot be read says what is true at that point. The first two
// reads happen before any request; the third follows the resolver's network read of the bound
// session's end, so it may only say that no mutation was sent.
func TestModelGroupDeleteSnapshotFailureSaysWhatWasSent3693(t *testing.T) {
	del := mg3624Writes()[1]
	for _, tc := range []struct {
		name     string
		failAt   int
		wantSent string
		wantOps  string // the COMPLETE request log
	}{
		{"before the prompt", 1, "nothing was sent", ""},
		{"after the prompt", 2, "nothing was sent", ""},
		{"after the resolver's read", 3, "no mutation was sent", "GetBoundSessionEnd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, calls := mgHeaderServer1503(t, map[string]string{del.op: del.ok})
			dir := teamGitDir(t)
			if err := os.WriteFile(filepath.Join(dir, "hadron-team-session.json"), []byte(bindingWithTeamFixture), 0o600); err != nil {
				t.Fatal(err)
			}
			setTeamBindingServer(t, url)
			f, _ := testFactory(t)
			root := NewRootCmd(f)
			real, reads := f.BindingSnapshot, 0 // after NewRootCmd, which installs the real one
			f.BindingSnapshot = func(ctx context.Context) (string, error) {
				if reads++; reads == tc.failAt {
					return "", errors.New("unreadable")
				}
				return real(ctx)
			}
			root.SetArgs([]string{"agent", "model-group", "delete", mg3624Agent, "g1", "--yes", "--server", url})
			err := root.Execute()
			want := "cannot read this worktree's session binding for this model-group delete; " + tc.wantSent + ". "
			if err == nil || exitCodeFor(err) != exitcode.Usage || !strings.Contains(err.Error(), want) {
				t.Fatalf("want a usage refusal containing %q, got %v", want, err)
			}
			var ops []string
			for _, c := range calls() {
				ops = append(ops, c.op)
			}
			if got := strings.Join(ops, ","); got != tc.wantOps {
				t.Fatalf("request log = %q, want %q", got, tc.wantOps)
			}
		})
	}
}
