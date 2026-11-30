package repoguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// cli#3381: in a git checkout the retired-tools sweep judges only what the
// repository tracks, so an untracked or excluded local file (a host's harness
// settings) cannot fail it. Without a .git at the root (a source archive) it
// reads every file, as before. The names under test come from retiredTools, so
// this file never spells one.

// put writes body to root/rel, creating the directories.
func put(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// git runs git in root, free of the caller's repository variables.
func git(t *testing.T, root string, args ...string) {
	t.Helper()
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE"} {
		if v, ok := os.LookupEnv(name); ok {
			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.Setenv(name, v) }()
		}
	}
	if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// checkout is a new repository tracking one clean file.
func checkout(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	git(t, root, "init", "-q")
	put(t, root, "README.md", "clean\n")
	git(t, root, "add", "-f", "README.md")
	return root
}

func wantHits(t *testing.T, root string, want ...string) {
	t.Helper()
	got, err := retiredToolHits(root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("hits = %q, want %q", got, want)
	}
}

func TestRetiredToolSweepSkipsExcludedAndUntrackedFiles3381(t *testing.T) {
	root := checkout(t)
	name := retiredTools[1] + "\n"
	put(t, root, ".git/info/exclude", ".claude/settings.local.json\n**/.claude/settings.local.json.bak-*\n")
	put(t, root, ".claude/settings.local.json", name)
	put(t, root, "sub/.claude/settings.local.json.bak-1", name)
	put(t, root, ".gitignore", "ignored.txt\n")
	put(t, root, "ignored.txt", name)
	put(t, root, "untracked.txt", name)
	wantHits(t, root)
}

func TestRetiredToolSweepReportsTrackedFiles3381(t *testing.T) {
	root := checkout(t)
	put(t, root, "scripts/with space é.sh", "ok\n"+retiredTools[0]+"\n")
	// Tracked although an ignore rule matches it: tracked decides.
	put(t, root, ".gitignore", "forced.txt\n")
	put(t, root, "forced.txt", retiredTools[1])
	put(t, root, "docs/plans/history.md", retiredTools[0])
	// Build output is skipped only where nothing says what is tracked.
	put(t, root, "bin/tracked.sh", retiredTools[0])
	git(t, root, "add", "-f", ".")
	wantHits(t, root,
		filepath.FromSlash("bin/tracked.sh")+":1: "+retiredTools[0],
		"forced.txt:1: "+retiredTools[1],
		filepath.FromSlash("scripts/with space é.sh")+":2: "+retiredTools[0])
}

func TestRetiredToolSweepSkipsADeletedTrackedFile3381(t *testing.T) {
	root := checkout(t)
	put(t, root, "gone.txt", retiredTools[0])
	put(t, root, "dir/gone.txt", retiredTools[0])
	git(t, root, "add", "-f", "gone.txt", "dir/gone.txt")
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	// A directory replaced by a file: its tracked children are gone too.
	if err := os.RemoveAll(filepath.Join(root, "dir")); err != nil {
		t.Fatal(err)
	}
	put(t, root, "dir", "now a file\n")
	wantHits(t, root)
}

// A source archive has no .git, also when it is unpacked inside some other
// repository that tracks none of it: every file is read.
func TestRetiredToolSweepOutsideACheckoutReadsEveryFile3381(t *testing.T) {
	outer := checkout(t)
	root := filepath.Join(outer, "unpacked")
	put(t, root, "notes.txt", retiredTools[0])
	put(t, root, "bin/built", retiredTools[0])
	wantHits(t, root, "notes.txt:1: "+retiredTools[0])
}

// git sets these in hooks; the sweep must still list the tree it was given.
func TestRetiredToolSweepIgnoresTheCallersGitVariables3381(t *testing.T) {
	root := checkout(t)
	put(t, root, "tracked.txt", retiredTools[0])
	git(t, root, "add", "-f", "tracked.txt")
	other := checkout(t)
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other, ".git", "index"))
	wantHits(t, root, "tracked.txt:1: "+retiredTools[0])
}

// A checkout the sweep cannot list, or one where it would read nothing, fails:
// it must never pass by judging no file.
func TestRetiredToolSweepFailsRatherThanPassOnNothing3381(t *testing.T) {
	t.Run("broken .git", func(t *testing.T) {
		root := t.TempDir()
		put(t, root, ".git", "gitdir: "+filepath.Join(root, "missing")+"\n")
		put(t, root, "notes.txt", "clean\n")
		if hits, err := retiredToolHits(root); err == nil {
			t.Errorf("no error, hits = %q", hits)
		}
	})
	t.Run("tracked file the walk cannot reach", func(t *testing.T) {
		root := checkout(t)
		put(t, root, "dir/tracked.txt", "clean\n")
		git(t, root, "add", "-f", "dir/tracked.txt")
		if err := os.Rename(filepath.Join(root, "dir"), filepath.Join(root, "moved")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("moved", filepath.Join(root, "dir")); err != nil {
			t.Skipf("no symlinks here: %v", err)
		}
		if hits, err := retiredToolHits(root); err == nil {
			t.Errorf("no error, hits = %q", hits)
		}
	})
	t.Run("nothing tracked", func(t *testing.T) {
		root := t.TempDir()
		git(t, root, "init", "-q")
		put(t, root, "notes.txt", "clean\n")
		if hits, err := retiredToolHits(root); err == nil {
			t.Errorf("no error, hits = %q", hits)
		}
	})
}
