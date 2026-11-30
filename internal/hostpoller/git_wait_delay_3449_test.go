//go:build linux

package hostpoller

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// hadron-cli#3449 (blind review of #3455, F1): cancelling a Git read kills git,
// not a process git started that still holds the output pipe. Without a wait
// delay the read waits for that process, and the relaunch job with it.

// fakeGit3449 puts a "git" on PATH that runs script, and shortens the delay.
func fakeGit3449(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := gitWaitDelay
	gitWaitDelay = 200 * time.Millisecond
	t.Cleanup(func() { gitWaitDelay = old })
}

func TestACancelledGitReadEndsThoughAHelperHoldsThePipe3449(t *testing.T) {
	fakeGit3449(t, "sleep 8 &\nsleep 8")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	began := time.Now()
	_, err := GitTree(ctx, t.TempDir())
	if took := time.Since(began); took > 4*time.Second {
		t.Fatalf("the read waited %s for a helper that outlived git", took)
	}
	if err == nil {
		t.Fatal("a cancelled read is an error, never a tree state")
	}
}

// A helper that outlives a git which succeeded costs the delay, not the answer.
func TestAGitReadThatSucceededKeepsItsAnswer3449(t *testing.T) {
	fakeGit3449(t, "sleep 8 &\necho answer")
	began := time.Now()
	out, _, err := runGitTree(context.Background(), t.TempDir(), "rev-parse")
	if took := time.Since(began); took > 4*time.Second {
		t.Fatalf("the read waited %s for a helper that outlived git", took)
	}
	if err != nil || out != "answer" {
		t.Fatalf("out = %q, err = %v; want the answer git gave", out, err)
	}
}

// A git that failed still fails, helper or not.
func TestAGitReadThatFailedStaysFailed3449(t *testing.T) {
	fakeGit3449(t, "sleep 8 &\necho answer\nexit 3")
	if _, _, err := runGitTree(context.Background(), t.TempDir(), "rev-parse"); err == nil {
		t.Fatal("exit 3 reported as success")
	}
}
