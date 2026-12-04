package hostpoller

import "os"

// trustWalk is the filesystem the reload trust check reads (Unix; the Windows
// stub takes it for the shared signature). The zero value uses the real one;
// the poller carries it (Poller.trust) so a test substitutes a probe on its
// own poller — a package-level variable would be shared by every test at
// once, so tests that override it could not run in parallel (cli#2653 item 3).
type trustWalk struct {
	// lstatFn reads a followed symlink's own metadata; a test can report a
	// link another user owns (a test cannot create one).
	lstatFn func(string) (os.FileInfo, error)
	// readlinkFn reads a followed symlink's target; a test can make the read
	// fail on a link the walk has already listed (cli#2653 item 7).
	readlinkFn func(string) (string, error)
	// statFn reads a path's metadata following symlinks, as the kernel does; a
	// test can show what happens when a path cannot be stat'ed (cli#2697).
	statFn func(string) (os.FileInfo, error)
}

func (w trustWalk) lstat(name string) (os.FileInfo, error) {
	if w.lstatFn != nil {
		return w.lstatFn(name)
	}
	return os.Lstat(name)
}

func (w trustWalk) readLink(name string) (string, error) {
	if w.readlinkFn != nil {
		return w.readlinkFn(name)
	}
	return os.Readlink(name)
}

func (w trustWalk) stat(name string) (os.FileInfo, error) {
	if w.statFn != nil {
		return w.statFn(name)
	}
	return os.Stat(name)
}
