package modelreport

import (
	"os"
	"path/filepath"
	"testing"
)

const findID3524 = "693233eb-7c31-4348-bea4-e77b622c60fd"

func transcript3524(t *testing.T, file string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A directory replaced by a symlink while the lookup runs is not followed,
// whether it then points outside the root or elsewhere inside it.
func TestOwnTranscriptNeverFollowsADirectorySwappedMidLookup3524(t *testing.T) {
	for _, where := range []string{"outside the root", "inside the root"} {
		t.Run(where, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", home)
			t.Setenv("CLAUDE_CODE_SESSION_ID", findID3524)
			projects := filepath.Join(home, "projects")
			dir := filepath.Join(projects, "-work")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			target := t.TempDir()
			if where == "inside the root" {
				// Two levels down, where the lookup itself never reads.
				target = filepath.Join(projects, "-work-other", "deeper")
			}
			transcript3524(t, filepath.Join(target, findID3524+".jsonl"))
			old := beforeDescend
			t.Cleanup(func() { beforeDescend = old })
			beforeDescend = func(path string) {
				if filepath.Base(path) != "-work" {
					return
				}
				link := target
				if where == "inside the root" {
					link = filepath.Join("-work-other", "deeper")
				}
				if err := os.Remove(dir); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(link, dir); err != nil {
					t.Skip(err)
				}
			}
			if got, ok := OwnTranscript("claude"); ok {
				t.Fatalf("followed a swapped directory: %s", got)
			}
		})
	}
}

// The id is a UUID; anything else names no transcript, even if a file matches.
func TestOwnTranscriptWantsAUUID3524(t *testing.T) {
	for _, id := range []string{"----------------", "0123456789abcdef0123", "693233eb7c314348bea4e77b622c60fd", findID3524 + "-0"} {
		home := t.TempDir()
		t.Setenv("CLAUDE_CONFIG_DIR", home)
		t.Setenv("CLAUDE_CODE_SESSION_ID", id)
		transcript3524(t, filepath.Join(home, "projects", "-work", id+".jsonl"))
		if got, ok := OwnTranscript("claude"); ok {
			t.Errorf("%q matched %s", id, got)
		}
	}
}

// A directory moved away and replaced by a link to its new name is the same
// inode, yet it is a link: it is not followed.
func TestOwnTranscriptNeverFollowsADirectoryMovedAndLinked3524(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", home)
	t.Setenv("CLAUDE_CODE_SESSION_ID", findID3524)
	projects := filepath.Join(home, "projects")
	transcript3524(t, filepath.Join(projects, "-work", findID3524+".jsonl"))
	old := beforeDescend
	t.Cleanup(func() { beforeDescend = old })
	beforeDescend = func(path string) {
		if filepath.Base(path) != "-work" {
			return
		}
		if err := os.Rename(path, filepath.Join(projects, "-moved")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("-moved", path); err != nil {
			t.Skip(err)
		}
	}
	if got, ok := OwnTranscript("claude"); ok {
		t.Fatalf("followed a moved directory through its link: %s", got)
	}
}

// A directory above the one being searched replaced after it was opened: the
// path found through it is not recorded.
func TestOwnTranscriptChecksThePathItReturns3524(t *testing.T) {
	home := t.TempDir()
	const id = "01a232b1-1a18-7ea3-baf1-638ebbb49c81"
	t.Setenv("CODEX_HOME", home)
	t.Setenv("CODEX_THREAD_ID", id)
	sessions := filepath.Join(home, "sessions")
	transcript3524(t, filepath.Join(sessions, "2026", "12", "01", "rollout-2026-12-01T17-39-58-"+id+".jsonl"))
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "12", "01"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := beforeDescend
	t.Cleanup(func() { beforeDescend = old })
	beforeDescend = func(path string) {
		if filepath.Base(path) != "12" {
			return
		}
		year := filepath.Dir(path)
		if err := os.Rename(year, year+"-moved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, year); err != nil {
			t.Skip(err)
		}
	}
	if got, ok := OwnTranscript("codex"); ok {
		t.Fatalf("recorded a path through a replaced directory: %s", got)
	}
}
