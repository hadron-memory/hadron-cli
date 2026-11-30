//go:build !windows

package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmd/team"
)

// hadron-cli#3346 D1 and D2: the exit helper's recovery prompt file (cli#3341 item 7) on a failed write.

// promptFileOf3346 is the receipt's promptFile, "<absent>" when the key is missing.
func promptFileOf3346(t *testing.T, out string) string {
	t.Helper()
	var d map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	raw, ok := d["promptFile"]
	if !ok {
		return "<absent>"
	}
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

// D1 + D2: a failed prompt-file write leaves no file at the path (never the previous reset's), and the receipt says
// promptFile "failed"; a written one says "written".
func TestResetContextPromptFileWriteFailureLeavesNoStaleFile3346(t *testing.T) {
	bindWorktree(t)
	t.Setenv(team.AgentPIDEnv, "")
	url, _ := shedServer(t, nil)

	_, out, _, err := runRig3299(t, url, nil, nil)
	if err != nil {
		t.Fatalf("reset-context: %v", err)
	}
	if got := promptFileOf3346(t, out); got != "written" {
		t.Errorf("a written prompt file is promptFile \"written\", got %q: %s", got, out)
	}
	path := filepath.Join(os.Getenv(team.GitDirEnv), "hadron-team-recovery-prompt.md")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the first reset leaves its prompt file at %s: %v", path, err)
	}

	t.Cleanup(team.SetRecoveryPromptWriteFailForTest())
	_, out, errOut, err := runRig3299(t, url, nil, nil)
	if err != nil {
		t.Fatalf("reset-context: %v", err)
	}
	if got := promptFileOf3346(t, out); got != "failed" {
		t.Errorf("a failed prompt-file write is promptFile \"failed\", got %q: %s", got, out)
	}
	if !strings.Contains(errOut, "recovery prompt file could not be written") {
		t.Errorf("stderr still says so: %q", errOut)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("a failed write leaves no prompt file at the path, never the previous reset's (stat: %v)", err)
	}
}

// D2: no exit helper consumes a prompt file: promptFile is "none".
func TestResetContextPromptFileNoneWithoutAHelper3346(t *testing.T) {
	bindWorktree(t)
	t.Setenv(team.AgentPIDEnv, "")
	url, _ := shedServer(t, nil)
	_, out, _, err := runRig3299(t, url, func(t *testing.T, r *helperRig) {
		if err := os.Remove(r.cfg); err != nil {
			t.Fatal(err)
		}
	}, nil)
	if err != nil {
		t.Fatalf("reset-context: %v", err)
	}
	if got := promptFileOf3346(t, out); got != "none" {
		t.Errorf("no helper: promptFile \"none\", got %q: %s", got, out)
	}
}
