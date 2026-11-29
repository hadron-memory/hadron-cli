//go:build unix

package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hadron-cli#3316 (follow-up to #3299): the exit helper's ancestor walk must keep going past a directory that
// group and others cannot enter. A group- or world-writable ancestor ABOVE such a sealed directory can still rename
// the sealed directory itself, and with it the helper.
//
// Every chain here is built by the test below its own t.TempDir(), never relying on the host's TMPDIR ancestors:
// those may be group-writable on a CI host. The refusal is found at the test's own writable directory, below any host
// ancestor, so the host's chain cannot change what these pins see.

// mkChain3316 makes base/<names...> with the given modes (the umask cannot interfere: each is chmod-ed) and returns
// the deepest path. modes and names pair up.
func mkChain3316(t *testing.T, base string, names []string, modes []os.FileMode) string {
	t.Helper()
	dir := base
	for i, name := range names {
		dir = filepath.Join(dir, name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, modes[i]); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// A helper in a sealed directory (0700) under a world-writable, non-sticky ancestor is refused: that ancestor can
// rename the sealed directory. On main the walk returned "" at the sealed directory and never judged it.
func TestUnsafeAncestorsKeepsWalkingPastASealedDirectory3316(t *testing.T) {
	base := t.TempDir()
	leaf := mkChain3316(t, base, []string{"open", "sealed", "bin"}, []os.FileMode{0o777, 0o700, 0o700})
	helper := filepath.Join(leaf, "helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	why := unsafeAncestors(helper)
	if !strings.Contains(why, "group or others can write") {
		t.Fatalf("a writable ancestor above a sealed directory must be refused, got %q", why)
	}
}

// The same with a group-writable (not world-writable) ancestor.
func TestUnsafeAncestorsRefusesAGroupWritableAncestorAboveASealedDirectory3316(t *testing.T) {
	base := t.TempDir()
	leaf := mkChain3316(t, base, []string{"groupw", "sealed"}, []os.FileMode{0o770, 0o700})
	why := unsafeAncestors(filepath.Join(leaf, "helper"))
	if !strings.Contains(why, "group or others can write") {
		t.Fatalf("a group-writable ancestor above a sealed directory must be refused, got %q", why)
	}
}

// The refusal reaches the helper check end to end: a helper in a sealed directory under a writable ancestor answers
// the reason, not a path to run.
func TestExitHelperBehindASealedDirectoryUnderAWritableAncestorIsRefused3316(t *testing.T) {
	base := t.TempDir()
	leaf := mkChain3316(t, base, []string{"open", "sealed"}, []os.FileMode{0o777, 0o700})
	helper := filepath.Join(leaf, "helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfgBase := t.TempDir()
	cfgDir := filepath.Join(cfgBase, "hadron")
	if err := os.Mkdir(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", cfgBase)
	if err := os.WriteFile(filepath.Join(cfgDir, exitHelperFile), []byte(helper+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path, _, refusal, configured := lookupExitHelper()
	if !configured || path != "" || !strings.Contains(refusal, "group or others can write") {
		t.Fatalf("the helper check must refuse it with the reason (path %q, configured %v): %q", path, configured, refusal)
	}
}
