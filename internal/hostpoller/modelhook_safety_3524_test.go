package hostpoller

import (
	"os"
	"path/filepath"
	"testing"
)

// cli#3524 review fixes: what the install may not touch, and what it leaves
// behind when it writes nothing.

func read3524(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// A blank file is not JSON: only an absent one is created.
func TestStartLeavesABlankSettingsFile3524(t *testing.T) {
	for _, blank := range []string{"", "  \n"} {
		r, _, dir := hookStart(t, claudeProf, claudeAcct, nil, func(dir string) { writeFile3524(t, claudeHookFile(dir), blank) })
		if r.outcome != Succeeded {
			t.Fatalf("%+v", r)
		}
		if got := read3524(t, claudeHookFile(dir)); got != blank {
			t.Fatalf("a blank file %q was rewritten:\n%s", blank, got)
		}
	}
}

// A Codex home inside a Git worktree gets nothing: writing there could dirty
// the tree or edit a tracked file.
func TestStartWritesNoCodexHookInsideAGitWorktree3524(t *testing.T) {
	for _, name := range []string{"direct", "through a symlink"} {
		t.Run(name, func(t *testing.T) {
			repo := t.TempDir()
			gitInit3524(t, repo)
			home := filepath.Join(repo, "nested", "codexhome")
			if err := os.MkdirAll(home, 0o700); err != nil {
				t.Fatal(err)
			}
			configured := home
			if name == "through a symlink" {
				configured = filepath.Join(t.TempDir(), "link")
				if err := os.Symlink(home, configured); err != nil {
					t.Skip(err)
				}
			}
			prof := LauncherProfile{Family: "codex", Mode: ModeLong, Account: "a"}
			r, rec, _ := hookStart(t, prof, AccountProfile{Bin: "codex", CodexHome: configured}, map[string]any{"family": "codex"}, nil)
			if r.outcome != Succeeded || len(rec.specs) != 1 {
				t.Fatalf("%+v", r)
			}
			if _, err := os.Stat(filepath.Join(home, "hooks.json")); !os.IsNotExist(err) {
				t.Fatalf("written inside a worktree: %v", err)
			}
		})
	}
}

// excludeOf is the repository's info/exclude as it stands.
func excludeOf(t *testing.T, dir string) string {
	t.Helper()
	return read3524(t, filepath.Join(dir, ".git", "info", "exclude"))
}

// An install that writes no hook leaves info/exclude as it found it, however
// often it is tried.
func TestInstallThatCannotIgnoreTheFileLeavesExcludeAlone3524(t *testing.T) {
	dir := t.TempDir()
	gitInit3524(t, dir)
	writeFile3524(t, filepath.Join(dir, ".gitignore"), "!.claude/settings.local.json\n")
	before := excludeOf(t, dir)
	for range 2 {
		if wrote, err := installModelHook(t.Context(), modelHookTarget{root: dir, rel: claudeHookRel, worktree: true}); wrote || err == nil {
			t.Fatalf("wrote %v, err %v", wrote, err)
		}
		if got := excludeOf(t, dir); got != before {
			t.Fatalf("info/exclude changed:\n%q\nwas\n%q", got, before)
		}
	}
}

func TestInstallWhoseWriteFailsTakesItsExcludeLineBack3524(t *testing.T) {
	dir := t.TempDir()
	gitInit3524(t, dir)
	closed := filepath.Join(dir, ".claude")
	if err := os.Mkdir(closed, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
	if probe, err := os.Create(filepath.Join(closed, "probe")); err == nil {
		_ = probe.Close()
		t.Skip("this user writes to a read-only directory")
	}
	before := excludeOf(t, dir)
	if wrote, err := installModelHook(t.Context(), modelHookTarget{root: dir, rel: claudeHookRel, worktree: true}); wrote || err == nil {
		t.Fatalf("wrote %v, err %v", wrote, err)
	}
	if got := excludeOf(t, dir); got != before {
		t.Fatalf("info/exclude changed:\n%q\nwas\n%q", got, before)
	}
}

// Settings saved while the hook was being added are never replaced by the
// earlier snapshot.
func TestInstallKeepsAnEditMadeWhileItRan3524(t *testing.T) {
	for name, seed := range map[string]string{"an existing file": `{"a":1}`, "a new file": ""} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			file := filepath.Join(home, codexHookRel)
			if seed != "" {
				writeFile3524(t, file, seed)
			}
			const edit = `{"saved":"meanwhile"}`
			old := beforeHookReplace
			t.Cleanup(func() { beforeHookReplace = old })
			beforeHookReplace = func(string) { writeFile3524(t, file, edit) }
			if wrote, err := installModelHook(t.Context(), modelHookTarget{root: home, rel: codexHookRel}); wrote || err == nil {
				t.Fatalf("wrote %v, err %v", wrote, err)
			}
			if got := read3524(t, file); got != edit {
				t.Fatalf("the edit was replaced:\n%s", got)
			}
			if left, _ := filepath.Glob(filepath.Join(home, "*.tmp")); len(left) != 0 {
				t.Fatalf("temporary files left: %v", left)
			}
		})
	}
}

func TestInstallKeepsAnExcludeEditMadeWhileItRan3524(t *testing.T) {
	dir := t.TempDir()
	gitInit3524(t, dir)
	exclude := filepath.Join(dir, ".git", "info", "exclude")
	old := beforeHookReplace
	t.Cleanup(func() { beforeHookReplace = old })
	beforeHookReplace = func(rel string) {
		if rel == "exclude" {
			writeFile3524(t, exclude, "/mine\n")
		}
	}
	if wrote, err := installModelHook(t.Context(), modelHookTarget{root: dir, rel: claudeHookRel, worktree: true}); wrote || err == nil {
		t.Fatalf("wrote %v, err %v", wrote, err)
	}
	if got := excludeOf(t, dir); got != "/mine\n" {
		t.Fatalf("the edit was replaced: %q", got)
	}
}

// Taking the rule back keeps a line someone else added meanwhile, and removes
// an exclude file the install created.
func TestInstallUndoOfItsExcludeLine3524(t *testing.T) {
	for name, c := range map[string]struct {
		had    bool
		edit   string
		wanted string
	}{
		"edited meanwhile": {true, "/mine\n", "/mine\n"},
		"created by it":    {false, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			gitInit3524(t, dir)
			exclude := filepath.Join(dir, ".git", "info", "exclude")
			if err := os.Remove(exclude); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if c.had {
				writeFile3524(t, exclude, "/before\n")
			}
			old := beforeHookReplace
			t.Cleanup(func() { beforeHookReplace = old })
			// Fail the config write after the rule is in, editing the exclude first.
			beforeHookReplace = func(rel string) {
				if rel != claudeHookRel {
					return
				}
				if c.edit != "" {
					writeFile3524(t, exclude, excludeOf(t, dir)+c.edit)
				}
				writeFile3524(t, claudeHookFile(dir), `{"saved":"meanwhile"}`)
			}
			if wrote, err := installModelHook(t.Context(), modelHookTarget{root: dir, rel: claudeHookRel, worktree: true}); wrote || err == nil {
				t.Fatalf("wrote %v, err %v", wrote, err)
			}
			if !c.had {
				if _, err := os.Stat(exclude); !os.IsNotExist(err) {
					t.Fatalf("the exclude file it created is still there: %v", err)
				}
			} else if got := excludeOf(t, dir); got != "/before\n"+c.wanted {
				t.Fatalf("info/exclude = %q", got)
			}
		})
	}
}

// The rule the install added is found by where it was put, not by its text:
// at the very top of the file, and beside another writer's identical line.
func TestInstallUndoFindsItsOwnExcludeLine3524(t *testing.T) {
	for name, c := range map[string]struct {
		start, after, want string
		gone               bool
	}{
		"first line, another writer after it":    {"", "/theirs\n", "/theirs\n", false},
		"the same rule from another writer":      {"/before\n", "/" + claudeHookRel + "\n", "/before\n/" + claudeHookRel + "\n", false},
		"an unterminated original, a rule after": {"/before", "/theirs\n", "/before\n/theirs\n", false},
		"an unterminated original, nothing else": {"/before", "", "/before", false},
		"nothing else wrote":                     {"", "", "", true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			gitInit3524(t, dir)
			exclude := filepath.Join(dir, ".git", "info", "exclude")
			if c.start == "" {
				_ = os.Remove(exclude)
			} else {
				writeFile3524(t, exclude, c.start)
			}
			old := beforeHookReplace
			t.Cleanup(func() { beforeHookReplace = old })
			beforeHookReplace = func(rel string) {
				if rel != claudeHookRel {
					return
				}
				if c.after != "" {
					writeFile3524(t, exclude, excludeOf(t, dir)+c.after)
				}
				writeFile3524(t, claudeHookFile(dir), `{"saved":"meanwhile"}`)
			}
			if wrote, err := installModelHook(t.Context(), modelHookTarget{root: dir, rel: claudeHookRel, worktree: true}); wrote || err == nil {
				t.Fatalf("wrote %v, err %v", wrote, err)
			}
			if c.gone {
				if _, err := os.Stat(exclude); !os.IsNotExist(err) {
					t.Fatalf("the exclude file it created is still there: %v", err)
				}
			} else if got := excludeOf(t, dir); got != c.want {
				t.Fatalf("info/exclude = %q, want %q", got, c.want)
			}
		})
	}
}

// A file rewritten from the top cannot be told from the install's own rule:
// it is left as it is.
func TestInstallUndoLeavesAFileRewrittenUnderIt3524(t *testing.T) {
	dir := t.TempDir()
	gitInit3524(t, dir)
	exclude := filepath.Join(dir, ".git", "info", "exclude")
	old := beforeHookReplace
	t.Cleanup(func() { beforeHookReplace = old })
	beforeHookReplace = func(rel string) {
		if rel == claudeHookRel {
			writeFile3524(t, exclude, "/rewritten\n")
			writeFile3524(t, claudeHookFile(dir), `{"saved":"meanwhile"}`)
		}
	}
	if wrote, err := installModelHook(t.Context(), modelHookTarget{root: dir, rel: claudeHookRel, worktree: true}); wrote || err == nil {
		t.Fatalf("wrote %v, err %v", wrote, err)
	}
	if got := excludeOf(t, dir); got != "/rewritten\n" {
		t.Fatalf("info/exclude = %q", got)
	}
}
