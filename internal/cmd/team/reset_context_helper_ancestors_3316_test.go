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
// Every chain here is built by the test below its own t.TempDir(), and the walk is ended at that chain's top
// (unsafeAncestorsUpTo, or SetExitHelperWalkEndForTest end to end): the host's TMPDIR ancestors may be group-writable
// on a CI host, and the walk judges from the root down, so an unbounded walk could refuse for that reason instead.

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
	top := top3316(t)
	leaf := mkChain3316(t, top, []string{"open", "sealed", "bin"}, []os.FileMode{0o777, 0o700, 0o700})
	helper := filepath.Join(leaf, "helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	why := unsafeAncestorsUpTo(helper, top)
	if !strings.Contains(why, "group or others can write") {
		t.Fatalf("a writable ancestor above a sealed directory must be refused, got %q", why)
	}
}

// The same with a group-writable (not world-writable) ancestor.
func TestUnsafeAncestorsRefusesAGroupWritableAncestorAboveASealedDirectory3316(t *testing.T) {
	top := top3316(t)
	leaf := mkChain3316(t, top, []string{"groupw", "sealed"}, []os.FileMode{0o770, 0o700})
	why := unsafeAncestorsUpTo(filepath.Join(leaf, "helper"), top)
	if !strings.Contains(why, "group or others can write") {
		t.Fatalf("a group-writable ancestor above a sealed directory must be refused, got %q", why)
	}
}

// The refusal reaches the helper check end to end: a helper in a sealed directory under a writable ancestor answers
// the reason, not a path to run.
func TestExitHelperBehindASealedDirectoryUnderAWritableAncestorIsRefused3316(t *testing.T) {
	top := top3316(t)
	t.Cleanup(SetExitHelperWalkEndForTest(top))
	leaf := mkChain3316(t, top, []string{"open", "sealed"}, []os.FileMode{0o777, 0o700})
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

// symlinkTo3316 makes link -> target (both absolute) and returns link.
func symlinkTo3316(t *testing.T, target, link string) string {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return link
}

// LOCAL P2 on #3344: the walk judged only the RESOLVED chain, so a helper configured through a symlink kept in a
// world-writable non-sticky directory was accepted: whoever can write that directory can repoint the link. The
// directory holding a link is a directory on the way, and must be judged as one.
func TestUnsafeAncestorsRefusesALinkKeptInAWritableDirectory3316(t *testing.T) {
	top := top3316(t)
	clean := mkChain3316(t, top, []string{"clean", "bin"}, []os.FileMode{0o700, 0o700})
	open := mkChain3316(t, top, []string{"open"}, []os.FileMode{0o777})
	link := symlinkTo3316(t, clean, filepath.Join(open, "link"))
	if why := unsafeAncestorsUpTo(filepath.Join(link, "helper"), top); !strings.Contains(why, "group or others can write") {
		t.Fatalf("a link kept in a writable non-sticky directory must be refused, got %q", why)
	}
}

// A link in a sticky directory that the user owns cannot be renamed or replaced by anyone else, so it is allowed; the
// same link in a clean directory is allowed. Guards the fix against refusing every link.
func TestUnsafeAncestorsAllowsLinksInStickyAndCleanDirectories3316(t *testing.T) {
	top := top3316(t)
	clean := mkChain3316(t, top, []string{"clean", "bin"}, []os.FileMode{0o700, 0o700})
	sticky := mkChain3316(t, top, []string{"sticky"}, []os.FileMode{0o777 | os.ModeSticky})
	inSticky := symlinkTo3316(t, clean, filepath.Join(sticky, "link"))
	if why := unsafeAncestorsUpTo(filepath.Join(inSticky, "helper"), top); why != "" {
		t.Fatalf("a link of yours in a sticky directory is safe, got %q", why)
	}
	quiet := mkChain3316(t, top, []string{"quiet"}, []os.FileMode{0o755})
	inClean := symlinkTo3316(t, clean, filepath.Join(quiet, "link"))
	if why := unsafeAncestorsUpTo(filepath.Join(inClean, "helper"), top); why != "" {
		t.Fatalf("a link in a clean directory is safe, got %q", why)
	}
}

// Several hops: a link in a clean directory pointing at a second link that sits in a writable directory is refused
// at the second hop.
func TestUnsafeAncestorsFollowsEveryLinkHop3316(t *testing.T) {
	top := top3316(t)
	clean := mkChain3316(t, top, []string{"clean", "bin"}, []os.FileMode{0o700, 0o700})
	open := mkChain3316(t, top, []string{"open"}, []os.FileMode{0o777})
	second := symlinkTo3316(t, clean, filepath.Join(open, "second"))
	quiet := mkChain3316(t, top, []string{"quiet"}, []os.FileMode{0o755})
	first := symlinkTo3316(t, second, filepath.Join(quiet, "first"))
	if why := unsafeAncestorsUpTo(filepath.Join(first, "helper"), top); !strings.Contains(why, "group or others can write") {
		t.Fatalf("the second link's writable directory must be refused, got %q", why)
	}
}

// A link loop cannot be resolved: refused, never followed forever.
func TestUnsafeAncestorsRefusesALinkLoop3316(t *testing.T) {
	top := top3316(t)
	a := filepath.Join(top, "a")
	b := filepath.Join(top, "b")
	symlinkTo3316(t, b, a)
	symlinkTo3316(t, a, b)
	if why := unsafeAncestorsUpTo(filepath.Join(a, "helper"), top); !strings.Contains(why, "cannot be resolved") {
		t.Fatalf("a link loop must be refused, got %q", why)
	}
}

// Juniper F4: a stop that is not an ancestor of the path never ends the walk early: the walk still judges the real
// chain (here the writable ancestor), it does not skip it.
func TestUnsafeAncestorsStopOutsideTheChainDoesNotHideAWritableAncestor3316(t *testing.T) {
	top := top3316(t)
	leaf := mkChain3316(t, top, []string{"open", "sealed"}, []os.FileMode{0o777, 0o700})
	elsewhere := top3316(t)
	if why := unsafeAncestorsUpTo(filepath.Join(leaf, "helper"), elsewhere); !strings.Contains(why, "group or others can write") {
		t.Fatalf("an unrelated stop must not hide a writable ancestor, got %q", why)
	}
}

// LOCAL F2 (from #3299): the check just before the run is real: making an ancestor writable after the helper was
// validated makes signal() refuse, and the helper does not run.
func TestExitHelperIsRefusedWhenAnAncestorBecomesWritableBeforeTheRun3316(t *testing.T) {
	top := top3316(t)
	leaf := mkChain3316(t, top, []string{"mid", "bin"}, []os.FileMode{0o755, 0o700})
	marker := filepath.Join(top, "ran")
	script := filepath.Join(leaf, "helper")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho x > "+marker+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(SetExitHelperWalkEndForTest(top))
	fi, err := os.Lstat(script)
	if err != nil {
		t.Fatal(err)
	}
	h := exitHelper{path: script, checkpoint: "hrn:node:x:y:z", validated: fi}
	if err := os.Chmod(filepath.Dir(leaf), 0o777); err != nil {
		t.Fatal(err)
	}
	// signal answers one fixed phrase for every reason a helper changed (it never names a path); the ancestor
	// is the only thing that changed here, so this refusal is the pre-run re-check.
	if err := h.signal(); err == nil || err.Error() != "changed after it was checked" {
		t.Fatalf("a helper whose ancestor became writable must not be run, got %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the helper ran")
	}
}

// LOCAL F3: production walks to the filesystem root: the walk's end is empty unless a test sets it.
func TestExitHelperWalkEndIsEmptyInProduction3316(t *testing.T) {
	if exitHelperWalkEnd != "" {
		t.Fatalf("production must walk to the root, the end is %q", exitHelperWalkEnd)
	}
}

// A ".." after a link is resolved physically, as the kernel does: <clean>/hl/../helper with hl pointing into a
// writable directory runs the helper from that directory's parent, so the walk judges the writable directory's chain,
// not the lexical <clean>. (SECURITY P3-A and BLIND F4 on #3344.)
func TestUnsafeAncestorsResolvesDotDotAfterALinkPhysically3316(t *testing.T) {
	top := top3316(t)
	clean := mkChain3316(t, top, []string{"clean"}, []os.FileMode{0o755})
	open := mkChain3316(t, top, []string{"open"}, []os.FileMode{0o777})
	inside := mkChain3316(t, open, []string{"inside"}, []os.FileMode{0o700})
	hl := symlinkTo3316(t, inside, filepath.Join(clean, "hl"))
	// clean/hl/../helper is open/helper: its directory is the world-writable "open".
	if why := unsafeAncestorsUpTo(hl+"/../helper", top); !strings.Contains(why, "group or others can write") {
		t.Fatalf("a .. after a link must be resolved physically, got %q", why)
	}
}

// A ".." with no link before it still walks the real chain: a/b/../helper judges a.
func TestUnsafeAncestorsDotDotWithoutALinkWalksTheRealChain3316(t *testing.T) {
	top := top3316(t)
	a := mkChain3316(t, top, []string{"a", "b"}, []os.FileMode{0o755, 0o700})
	if why := unsafeAncestorsUpTo(a+"/../helper", top); why != "" {
		t.Fatalf("a clean chain with a .. is safe, got %q", why)
	}
	open := mkChain3316(t, top, []string{"open", "x"}, []os.FileMode{0o777, 0o700})
	if why := unsafeAncestorsUpTo(open+"/../helper", top); !strings.Contains(why, "group or others can write") {
		t.Fatalf("x/../helper runs from the writable open, got %q", why)
	}
}

// The ".." arm matters for what follows it: a relative link met after a ".." is looked up in the parent, and its
// relative target resolves from there. clean/sub/../lnk/helper, lnk -> ../open (writable), runs from open.
func TestUnsafeAncestorsDotDotThenARelativeLink3316(t *testing.T) {
	top := top3316(t)
	clean := mkChain3316(t, top, []string{"clean"}, []os.FileMode{0o755})
	sub := mkChain3316(t, clean, []string{"sub"}, []os.FileMode{0o700})
	mkChain3316(t, top, []string{"open"}, []os.FileMode{0o777})
	if err := os.Symlink("../open", filepath.Join(clean, "lnk")); err != nil {
		t.Fatal(err)
	}
	if why := unsafeAncestorsUpTo(sub+"/../lnk/helper", top); !strings.Contains(why, "group or others can write") {
		t.Fatalf("a relative link after a .. must resolve from the parent into the writable directory, got %q", why)
	}
}
