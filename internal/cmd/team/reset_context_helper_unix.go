//go:build unix

package team

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// fileInfoUID reports the owner of an Lstat result: its uid, and whether the stat could be read as one. A variable
// so a test can stand in for the kernel (#3348 item 4): an unprivileged test cannot construct a directory or link
// owned by ANOTHER user (one owned by root is trusted by design, so only a non-root stranger exercises the branch).
// path is the component being judged ("" for a file the caller already holds), so a stand-in can target one
// component; the real owner does not look at it.
var fileInfoUID = func(path string, fi os.FileInfo) (int, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}

// unsafeFile judges an Lstat result: a symlink or anything but a regular file, a file another user owns, or one
// group or others can write is refused. "" means safe. The same no-follow posture as the host credential store.
// The file must be YOURS exactly: root is trusted for the directories on the way, not for the helper itself.
func unsafeFile(fi os.FileInfo) string {
	switch {
	case fi.Mode()&os.ModeSymlink != 0:
		return "is a symlink"
	case !fi.Mode().IsRegular():
		return "is not a regular file"
	}
	if uid, ok := fileInfoUID("", fi); !ok || uid != os.Geteuid() {
		return "is not owned by you"
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return "is writable by group or others"
	}
	return ""
}

// openNoFollow opens path for reading without following a symlink at its last component.
func openNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}

// unsafeAncestors judges every directory on the way to path, up to the filesystem root: one another user owns (root
// and you are trusted) or that group or others can write (a sticky one, like /tmp, may be) lets someone swap the file,
// or rename a directory on the way to it. A directory group and others cannot enter does not end the walk: a writable
// ancestor above it can still rename it (cli#3316). Links are followed the way the kernel follows them, and the
// directory holding each link is judged too: whoever can write it can repoint the link. "" is safe.
func unsafeAncestors(path string) string { return unsafeAncestorsUpTo(path, exitHelperWalkEnd) }

// maxLinkHops bounds the links followed on the way to the helper, as the kernel does, so a loop is refused.
const maxLinkHops = 40

// unsafeAncestorsUpTo is the walk of unsafeAncestors. It resolves the directory of path from the root one component at
// a time, judging every directory it enters (and so the directory that holds each link it passes), and every link
// itself must be yours or root's. When stop is not "", directories strictly above stop are not judged: a test names
// the top of a chain it built itself, so a host's own ancestors (a group-writable TMPDIR parent on a CI host) cannot
// change what it sees. stop is a resolved path.
func unsafeAncestorsUpTo(path, stop string) string {
	const cannotResolve = "has a directory that cannot be resolved"
	if !filepath.IsAbs(path) {
		return cannotResolve
	}
	sep := string(filepath.Separator)
	resolved := sep
	if why := unsafeDir(resolved, stop); why != "" {
		return why
	}
	// The helper's directory is the path without its last component, NOT filepath.Dir(path): Dir cleans a ".." away
	// lexically, while the kernel resolves it physically, after any link before it. The ".." arm below does the
	// physical step.
	slash := strings.LastIndex(path, sep)
	pending := splitPath(path[:slash])
	hops := 0
	for len(pending) > 0 {
		comp := pending[0]
		pending = pending[1:]
		switch comp {
		case "", ".":
			continue
		case "..":
			resolved = filepath.Dir(resolved)
			continue
		}
		next := filepath.Join(resolved, comp)
		fi, err := os.Lstat(next)
		if err != nil {
			return cannotResolve
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			if hops++; hops > maxLinkHops {
				return cannotResolve
			}
			if uid, ok := fileInfoUID(next, fi); !ok || (uid != 0 && uid != os.Geteuid()) {
				return "has a link another user owns"
			}
			target, err := os.Readlink(next)
			if err != nil {
				return cannotResolve
			}
			if filepath.IsAbs(target) {
				resolved = sep
				if why := unsafeDir(resolved, stop); why != "" {
					return why
				}
			}
			pending = append(splitPath(target), pending...)
			continue
		}
		if !fi.IsDir() {
			return cannotResolve
		}
		if why := unsafeDirInfo(next, fi, stop); why != "" {
			return why
		}
		resolved = next
	}
	return ""
}

// splitPath splits a path into its components.
func splitPath(p string) []string { return strings.Split(p, string(filepath.Separator)) }

// unsafeDir judges the directory at dir.
func unsafeDir(dir, stop string) string {
	fi, err := os.Lstat(dir)
	if err != nil {
		return "has a directory that cannot be resolved"
	}
	return unsafeDirInfo(dir, fi, stop)
}

// unsafeDirInfo judges one directory on the way: another user's (root and you are trusted), or one group or others can
// write without the sticky bit, is refused. A directory strictly above stop is not judged (the test seam).
func unsafeDirInfo(dir string, fi os.FileInfo, stop string) string {
	if stop != "" && dir != stop && (dir == string(filepath.Separator) || strings.HasPrefix(stop, dir+string(filepath.Separator))) {
		return ""
	}
	if uid, ok := fileInfoUID(dir, fi); !ok || (uid != 0 && uid != os.Geteuid()) {
		return "is in a directory another user owns"
	}
	if fi.Mode().Perm()&0o022 != 0 && fi.Mode()&os.ModeSticky == 0 {
		return "is in a directory group or others can write"
	}
	return ""
}
