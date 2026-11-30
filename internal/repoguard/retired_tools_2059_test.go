package repoguard

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// retiredTools are host scripts the Team on Orca work removed (cli#2059, C4):
// Orca launches and the host poller relaunches, so nothing in this repo may
// name the old wrapper or the auto-shed hook. docs/plans/ keeps its design
// history and is the one exclusion; this file names them to search for them.
var retiredTools = []string{"worker-supervise", "worker-auto-shed"}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return d
		}
		if d == filepath.Dir(d) {
			t.Fatalf("no go.mod above %s", dir)
		}
	}
}

func TestNothingNamesTheRetiredHostTools2059(t *testing.T) {
	hits, err := retiredToolHits(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Errorf("%d reference(s) to a retired host tool outside docs/plans/ (cli#2059):\n%s", len(hits), strings.Join(hits, "\n"))
	}
}

// trackedFiles lists what the repository at root tracks, as slash-separated
// paths, or nil when root has no .git (a source archive).
func trackedFiles(root string) (map[string]bool, error) {
	if _, err := os.Lstat(filepath.Join(root, ".git")); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	cmd := exec.Command("git", "-C", root, "ls-files", "-z")
	// git sets these in hooks, and they would override -C.
	for _, kv := range os.Environ() {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE":
		default:
			cmd.Env = append(cmd.Env, kv)
		}
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files in %s: %w: %s", root, err, strings.TrimSpace(stderr.String()))
	}
	tracked := map[string]bool{}
	for _, name := range strings.Split(string(out), "\x00") {
		if name != "" {
			tracked[name] = true
		}
	}
	return tracked, nil
}

// retiredToolHits returns "path:line: name" for every line that names a retired
// tool in a file under root that git tracks (cli#3381), so a host's untracked
// or excluded files are not judged. Without a .git at root it reads every file
// but the build output in bin/ and dist/. In a checkout it fails rather than
// pass having read nothing, or having missed a tracked file that is there.
func retiredToolHits(root string) ([]string, error) {
	tracked, err := trackedFiles(root)
	if err != nil {
		return nil, err
	}
	read := 0
	self := filepath.Join("internal", "repoguard", "retired_tools_2059_test.go")
	var hits []string
	// The walk stays, filtered, so go's test cache still sees a new file arrive.
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			switch rel {
			case ".git", filepath.Join("docs", "plans"):
				return filepath.SkipDir
			case "bin", "dist":
				if tracked == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if rel == self || !d.Type().IsRegular() {
			return nil
		}
		if tracked != nil && !tracked[filepath.ToSlash(rel)] {
			return nil
		}
		delete(tracked, filepath.ToSlash(rel))
		read++
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(b), "\n") {
			for _, name := range retiredTools {
				if strings.Contains(line, name) {
					hits = append(hits, fmt.Sprintf("%s:%d: %s", rel, i+1, name))
				}
			}
		}
		return nil
	})
	if err != nil || tracked == nil {
		return hits, err
	}
	if read == 0 {
		return nil, fmt.Errorf("no tracked file read under %s", root)
	}
	// What is left was not read: deleted, a link or a submodule, exempt, or a
	// regular file the walk reached under no such name.
	for name := range tracked {
		if strings.HasPrefix(name, "docs/plans/") || filepath.FromSlash(name) == self {
			continue
		}
		info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name)))
		switch {
		case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
		case err != nil:
			return nil, err
		case info.Mode().IsRegular():
			return nil, fmt.Errorf("tracked file %s was not swept under %s", name, root)
		}
	}
	return hits, nil
}
