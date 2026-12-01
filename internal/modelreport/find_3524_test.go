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
