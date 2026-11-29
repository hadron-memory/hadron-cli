package hostcred

import (
	"os"
	"testing"
)

// hadron-cli#3321 F7: the predicate behind Windows' refuseSymlinkedLock runs on every platform.
func TestLinkedLock3321(t *testing.T) {
	for _, c := range []struct {
		name string
		mode os.FileMode
		want bool
	}{
		{"regular", 0o600, false},
		{"symlink", os.ModeSymlink | 0o777, true},
		{"irregular (a reparse point Go does not classify)", os.ModeIrregular, true},
		{"directory", os.ModeDir | 0o700, false},
	} {
		if got := linkedLock(c.mode); got != c.want {
			t.Errorf("%s: linkedLock(%v) = %v, want %v", c.name, c.mode, got, c.want)
		}
	}
}
