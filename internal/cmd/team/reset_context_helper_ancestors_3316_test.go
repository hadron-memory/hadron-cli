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

// top3316 makes the chain's own top directory (0700, owned by the test) and returns its resolved path, which the
// bounded walk takes as its end so nothing above it, the host's TMPDIR ancestors included, is judged.
func top3316(t *testing.T) string {
	t.Helper()
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(top, 0o700); err != nil {
		t.Fatal(err)
	}
	return top
}

// A chain of sealed directories below a clean top is safe: the walk judges them (owned by the test, no group or
// other write) and reaches the top. Guards the fix against refusing every sealed directory.
func TestUnsafeAncestorsAcceptsASealedChainBelowACleanTop3316(t *testing.T) {
	top := top3316(t)
	leaf := mkChain3316(t, top, []string{"a", "sealed", "bin"}, []os.FileMode{0o755, 0o700, 0o700})
	if why := unsafeAncestorsUpTo(filepath.Join(leaf, "helper"), top); why != "" {
		t.Fatalf("a sealed chain with no writable ancestor is safe, got %q", why)
	}
}

// The sticky branch: a world-writable sticky ancestor (like /tmp) is allowed, above a sealed directory too; the
// same ancestor without the sticky bit is refused (the red pin above).
func TestUnsafeAncestorsAllowsAStickyWritableAncestorAboveASealedDirectory3316(t *testing.T) {
	top := top3316(t)
	leaf := mkChain3316(t, top, []string{"sticky", "sealed"}, []os.FileMode{0o777 | os.ModeSticky, 0o700})
	if why := unsafeAncestorsUpTo(filepath.Join(leaf, "helper"), top); why != "" {
		t.Fatalf("a sticky writable ancestor is allowed, got %q", why)
	}
	notSticky := mkChain3316(t, top, []string{"open", "sealed"}, []os.FileMode{0o777, 0o700})
	if why := unsafeAncestorsUpTo(filepath.Join(notSticky, "helper"), top); !strings.Contains(why, "group or others can write") {
		t.Fatalf("the same ancestor without the sticky bit is refused, got %q", why)
	}
}

// The unenterable branch: a directory its own owner has sealed completely (mode 0) cannot be resolved through, so a
// helper below it is refused with that reason, not walked past. Not constructible as root, which can enter anything.
func TestUnsafeAncestorsRefusesAnUnenterableDirectoryOnTheWay3316(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can enter a directory of mode 0")
	}
	top := top3316(t)
	leaf := mkChain3316(t, top, []string{"closed", "bin"}, []os.FileMode{0o700, 0o700})
	closed := filepath.Dir(leaf)
	if err := os.Chmod(closed, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
	if why := unsafeAncestorsUpTo(filepath.Join(leaf, "helper"), top); !strings.Contains(why, "cannot be resolved") {
		t.Fatalf("a directory that cannot be entered must be refused, got %q", why)
	}
}
