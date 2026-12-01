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

// nativeIDRE bounds a tool's session id (both tools use UUIDs): nothing that
// could name a path or a pattern.
var nativeIDRE = regexp.MustCompile(`^[0-9A-Fa-f-]{16,64}$`)

// OwnTranscript is the transcript of the native session this process runs
// inside, named by the tool's own session id: Claude Code's
// $CLAUDE_CONFIG_DIR/projects/<project>/<CLAUDE_CODE_SESSION_ID>.jsonl, or
// Codex's rollout-…-<CODEX_THREAD_ID>.jsonl under
// $CODEX_HOME/sessions/<year>/<month>/<day>/. ok only when exactly one
// regular file matches: it never picks among several, or by age.
//
// The search is confined to the tool's transcript root (projects or sessions,
// as DefaultRoots names it). The root itself may be a symlink; no symlink below
// it is followed, so nothing outside it can match.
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
	found, complete := matchingFiles(filepath.Join(root, sub), depth, match)
	if !complete || len(found) != 1 {
		return "", false
	}
	abs, err := filepath.Abs(found[0])
	return abs, err == nil
}

// beforeDescend runs between finding a directory and opening it. A variable so
// a test can replace the directory at that point.
var beforeDescend = func(path string) {}

// matchingFiles lists the regular files match accepts exactly depth
// directories below dir. complete is false when a directory could not be
// read: a second match might be there.
func matchingFiles(dir string, depth int, match func(string) bool) (found []string, complete bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		switch {
		case depth > 0 && e.IsDir():
			beforeDescend(path)
			sub, ok := matchingFiles(path, depth-1, match)
			if !ok {
				return nil, false
			}
			found = append(found, sub...)
		case depth == 0 && e.Type().IsRegular() && match(e.Name()):
			found = append(found, path)
		}
	}
	return found, true
}
