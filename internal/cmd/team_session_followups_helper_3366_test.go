//go:build !windows

package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmd/team"
)

// hadron-cli#3366 E3 and E7: a failed prompt-file write names its cause on stderr, and the exit helper is then given
// the checkpoint only, never a prompt file.

func helperArgv3366(t *testing.T, rig *helperRig) string {
	t.Helper()
	raw, err := os.ReadFile(rig.marker)
	if err != nil {
		t.Fatalf("the helper did not run: %v", err)
	}
	return string(raw)
}

// E3 + E7 (argv): the injected write failure is named on stderr, and the helper's argv is --checkpoint only.
func TestResetContextFailedPromptWriteNamesTheCauseAndGivesCheckpointOnly3366(t *testing.T) {
	bindWorktree(t)
	t.Setenv(team.AgentPIDEnv, "")
	url, _ := shedServer(t, nil)
	t.Cleanup(team.SetRecoveryPromptWriteFailForTest())
	rig, out, errOut, err := runRig3299(t, url, nil, nil)
	if err != nil {
		t.Fatalf("reset-context: %v", err)
	}
	if got := promptFileOf3346(t, out); got != "failed" {
		t.Fatalf("promptFile is failed, got %q: %s", got, out)
	}
	if !strings.Contains(errOut, "recovery prompt file could not be written (injected write failure)") {
		t.Errorf("stderr names the underlying error: %q", errOut)
	}
	argv := helperArgv3366(t, rig)
	if !strings.Contains(argv, "--checkpoint ") || strings.Contains(argv, "--prompt-file") {
		t.Errorf("a failed write gives the helper --checkpoint only, got %q", argv)
	}
}

// E7 (remove failure): the previous reset's file cannot be removed (here a non-empty directory sits at its path), so
// the write is not attempted, the error is returned, and the helper is never pointed at the path.
func TestResetContextFailedRemoveOfThePromptFileGivesCheckpointOnly3366(t *testing.T) {
	bindWorktree(t)
	t.Setenv(team.AgentPIDEnv, "")
	url, _ := shedServer(t, nil)
	path := filepath.Join(os.Getenv(team.GitDirEnv), "hadron-team-recovery-prompt.md")
	if err := os.MkdirAll(filepath.Join(path, "stuck"), 0o755); err != nil {
		t.Fatal(err)
	}
	rig, out, errOut, err := runRig3299(t, url, nil, nil)
	if err != nil {
		t.Fatalf("reset-context: %v", err)
	}
	if got := promptFileOf3346(t, out); got != "failed" {
		t.Errorf("promptFile is failed when the old file cannot be removed, got %q: %s", got, out)
	}
	if !strings.Contains(errOut, "recovery prompt file could not be written (") {
		t.Errorf("stderr says so, with the cause: %q", errOut)
	}
	if argv := helperArgv3366(t, rig); strings.Contains(argv, "--prompt-file") {
		t.Errorf("the helper is not pointed at a prompt file, got %q", argv)
	}
}
