//go:build !windows

package cmd

import (
	"os"
	"strings"
	"testing"

	"github.com/hadron-memory/hadron-cli/internal/cmd/team"
)

// hadron-cli#3341 item 7: the exit helper of cli#3299 is given the CLI's rendered recovery prompt as a file, so a
// host stages the CLI's text and carries no copy of its own.

// The exit helper is given the rendered recovery prompt as a file, the same text --print-prompt prints.
func TestResetContextGivesTheHelperThePromptFile3341(t *testing.T) {
	bindWorktree(t)
	t.Setenv(team.AgentPIDEnv, "")
	url, _ := shedServer(t, registerOK3341()) // a clean hand-over: a failed one adds the draining take (cli#3360)
	rig, out, _, err := runRig3299(t, url, nil, nil)
	if err != nil {
		t.Fatalf("reset-context: %v", err)
	}
	if d := resetReceipt3299(t, out); d.Exit != "helper-pending" {
		t.Fatalf("want helper-pending, got %+v", d)
	}
	raw, err := os.ReadFile(rig.marker)
	if err != nil {
		t.Fatalf("the helper did not run: %v", err)
	}
	args := strings.Fields(string(raw))
	path := ""
	for i, a := range args {
		if a == "--prompt-file" && i+1 < len(args) {
			path = args[i+1]
		}
	}
	if path == "" || !strings.Contains(string(raw), "--checkpoint ") {
		t.Fatalf("the helper gets --checkpoint and --prompt-file <path>, got %q", raw)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the prompt file is readable: %v", err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the prompt file is private (0600): %v %v", fi, err)
	}
	if want := recoveryPrompt3341(t, "reset-context"); string(got) != want {
		t.Errorf("the prompt file holds what --print-prompt prints:\n--- file\n%s\n--- print-prompt\n%s", got, want)
	}
}
