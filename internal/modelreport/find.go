package modelreport

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// RecordTranscriptEnv marks a launch whose bind should record its own
// transcript (hadron-cli#3524): the host poller sets it to the tool it
// launches, "claude" or "codex". `sync-model` reads only a recorded
// transcript, so without it the model-report hook has nothing to read.
const RecordTranscriptEnv = "HADRON_RECORD_TRANSCRIPT"

// nativeIDRE is the shape of a tool's session id (both tools use UUIDs):
// nothing that could name a path or a pattern.
var nativeIDRE = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

// OwnTranscript is the transcript of the native session this process runs
// inside, named by the tool's own session id: Claude Code's
// $CLAUDE_CONFIG_DIR/projects/<project>/<CLAUDE_CODE_SESSION_ID>.jsonl, or
// Codex's rollout-…-<CODEX_THREAD_ID>.jsonl under
// $CODEX_HOME/sessions/<year>/<month>/<day>/. ok only when exactly one
// regular file matches: it never picks among several, or by age.
//
// The search is confined to the tool's transcript root (projects or sessions,
// as DefaultRoots names it). The root itself may be a symlink; the walk opens
// only plain directories below it and the path it returns is checked part by
// part. A swap in the moments between those checks, or after the path is
// returned, is not caught here: sync-model checks the recorded path again.
func OwnTranscript(tool string) (string, bool) {
	var idVar, rootVar, rootDir, sub string
	var depth int
	switch tool {
	case "claude":
		idVar, rootVar, rootDir, sub, depth = "CLAUDE_CODE_SESSION_ID", "CLAUDE_CONFIG_DIR", ".claude", "projects", 1
	case "codex":
		idVar, rootVar, rootDir, sub, depth = "CODEX_THREAD_ID", "CODEX_HOME", ".codex", "sessions", 3
	default:
		return "", false
	}
	id := os.Getenv(idVar)
	if !nativeIDRE.MatchString(id) {
		return "", false
	}
	root := os.Getenv(rootVar)
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", false
		}
		root = filepath.Join(home, rootDir)
	}
	match := func(name string) bool { return name == id+".jsonl" }
	if tool == "codex" {
		match = func(name string) bool {
			return strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, "-"+id+".jsonl")
		}
	}
	top := filepath.Join(root, sub)
	dir, err := os.OpenRoot(top)
	if err != nil {
		return "", false
	}
	defer func() { _ = dir.Close() }()
	found, complete := matchingFiles(dir, top, depth, match)
	if !complete || len(found) != 1 {
		return "", false
	}
	abs, err := filepath.Abs(found[0])
	return abs, err == nil && plainBelow(top, abs)
}

// plainBelow reports whether every part of path below top is a plain
// directory, and the last a regular file: no link, whatever replaced an entry
// during the search. The recorded path is checked again by sync-model.
func plainBelow(top, path string) bool {
	rel, err := filepath.Rel(top, path)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	for i := range parts {
		fi, err := os.Lstat(filepath.Join(append([]string{top}, parts[:i+1]...)...))
		if err != nil || i < len(parts)-1 && !fi.IsDir() || i == len(parts)-1 && !fi.Mode().IsRegular() {
			return false
		}
	}
	return true
}

// beforeDescend runs between finding a directory and opening it. A variable so
// a test can replace the directory at that point.
var beforeDescend = func(path string) {}

// matchingFiles lists the regular files match accepts exactly depth
// directories below dir, which is at path. complete is false when a directory
// could not be read or changed under the search: a second match might be there.
func matchingFiles(dir *os.Root, path string, depth int, match func(string) bool) (found []string, complete bool) {
	f, err := dir.Open(".")
	if err != nil {
		return nil, false
	}
	entries, err := f.ReadDir(-1)
	_ = f.Close()
	if err != nil {
		return nil, false
	}
	for _, e := range entries {
		name := filepath.Join(path, e.Name())
		switch {
		case depth > 0 && e.IsDir():
			sub, ok := openPlainDir(dir, e.Name(), name)
			if !ok {
				return nil, false
			}
			below, ok := matchingFiles(sub, name, depth-1, match)
			_ = sub.Close()
			if !ok {
				return nil, false
			}
			found = append(found, below...)
		case depth == 0 && e.Type().IsRegular() && match(e.Name()):
			found = append(found, name)
		}
	}
	return found, true
}

// openPlainDir opens the directory name in parent, refusing a symlink: what is
// opened must be the very directory Lstat saw.
func openPlainDir(parent *os.Root, name, path string) (*os.Root, bool) {
	seen, err := parent.Lstat(name)
	if err != nil || !seen.IsDir() {
		return nil, false
	}
	beforeDescend(path)
	sub, err := parent.OpenRoot(name)
	if err != nil {
		return nil, false
	}
	opened, err := sub.Stat(".")
	if err != nil || !os.SameFile(seen, opened) {
		_ = sub.Close()
		return nil, false
	}
	return sub, true
}
