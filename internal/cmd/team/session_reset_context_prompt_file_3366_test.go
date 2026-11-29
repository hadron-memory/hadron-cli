package team

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hadron-cli#3366 E11: writeRecoveryPromptFile refuses an empty prompt. It is defensive only (runShed always sets a
// recovery text), so nothing above it reaches the branch; this pins it directly. Removing the refusal would write an
// empty file and hand the exit helper a path with nothing in it.
func TestWriteRecoveryPromptFileRefusesAnEmptyPrompt3366(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(GitDirEnv, dir)
	path, err := writeRecoveryPromptFile(context.Background(), "")
	if err == nil || !strings.Contains(err.Error(), "no prompt") || path != "" {
		t.Fatalf("an empty prompt is refused with no path, got %q, %v", path, err)
	}
	if _, serr := os.Lstat(filepath.Join(dir, recoveryPromptFile)); !os.IsNotExist(serr) {
		t.Errorf("a refused prompt leaves no file (stat: %v)", serr)
	}
	// A non-empty one is written, so the refusal above is the emptiness and not the setup.
	if path, err = writeRecoveryPromptFile(context.Background(), "You are Iris.\n"); err != nil || path == "" {
		t.Fatalf("a non-empty prompt is written: %q, %v", path, err)
	}
}
