//go:build unix

package team

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// hadron-cli#3348 item 2: the pre-run re-check (exitHelper.signal, re-judging the helper just before it runs)
// answered ONE fixed phrase for every reason a helper changed, so nothing could say WHICH check refused. These pins
// hold the four re-check refusals distinguishable: the re-read (the helper is gone), the file checks (the file itself
// changed), the swap (the inode at the path is not the validated one) and the ancestor walk (a directory on the way
// changed). The error is never shown to a person — finishResetContext prints its own fixed line and discards it — so
// the distinction costs nothing a reader sees.

// rig3348 builds a runnable helper in a chain the test owns, bounds the walk at the chain's top, and returns the
// helper validated as lookupExitHelper would have.
func rig3348(t *testing.T) exitHelper {
	t.Helper()
	top := top3316(t)
	clean := mkChain3316(t, top, []string{"mid", "bin"}, []os.FileMode{0o755, 0o700})
	script := filepath.Join(clean, "helper")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(script)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(SetExitHelperWalkEndForTest(top))
	return exitHelper{path: script, checkpoint: "hrn:node:x:y:z", validated: fi}
}

// Every refusal is an error, no refused helper runs, and the four refusals are distinguishable: no two answer the
// same error. On main all four were the one phrase "changed after it was checked".
func TestExitHelperSignalRefusalsAreDistinguishable3348(t *testing.T) {
	// The re-read: the helper is gone before the run.
	gone := rig3348(t)
	if err := os.Remove(gone.path); err != nil {
		t.Fatal(err)
	}
	reread := gone.signal()

	// The file checks: the file itself became writable by others.
	mutated := rig3348(t)
	if err := os.Chmod(mutated.path, 0o722); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(mutated.path, 0o700) })
	fileCheck := mutated.signal()

	// The swap: a different inode sits at the path (moved aside, not removed, so the inode number is not reused).
	swappedRig := rig3348(t)
	if err := os.Rename(swappedRig.path, swappedRig.path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(swappedRig.path, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	swap := swappedRig.signal()

	// The ancestor walk: a directory on the way became writable by others.
	ancestryRig := rig3348(t)
	mid := filepath.Dir(filepath.Dir(ancestryRig.path))
	if err := os.Chmod(mid, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(mid, 0o700) })
	ancestry := ancestryRig.signal()

	cases := []struct {
		name string
		want error
		err  error
	}{
		{"the helper is gone", errExitHelperReread, reread},
		{"the file checks refuse", errExitHelperUnsafe, fileCheck},
		{"the helper was swapped", errExitHelperSwapped, swap},
		{"the ancestor walk refuses", errExitHelperAncestry, ancestry},
	}
	byText := map[string]string{}
	for _, tc := range cases {
		if tc.err == nil {
			t.Fatalf("%s: a refused helper must be an error, got nil (it ran)", tc.name)
		}
		if !errors.Is(tc.err, tc.want) {
			t.Errorf("%s: the refusal must say its check (%v), got %v", tc.name, tc.want, tc.err)
		}
		if other, dup := byText[tc.err.Error()]; dup {
			t.Errorf("%s and %s answer the same error %q: the re-check cannot say which check refused",
				other, tc.name, tc.err)
		}
		byText[tc.err.Error()] = tc.name
	}
}
