package orca

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestHostRosterAcceptsNewFamily3228(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "roster.json")
	body := fmt.Sprintf(`{"version":1,"app":"hrn:app:example.com:team","workers":[{"worker":"Alex","repo":%q,"family":"deepseek"}]}`, dir)
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readHostRoster(path); err != nil {
		t.Fatalf("valid new family rejected: %v", err)
	}
}

func TestHostRosterNormalizesAndValidatesFamily3228(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		in, want string
		valid    bool
	}{{" ANTHROPIC ", "claude", true}, {"OpenAI", "codex", true}, {"DeepSeek.v2", "deepseek.v2", true}, {"bad/family", "", false}, {"", "", false}} {
		t.Run(tc.in, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "roster.json")
			body := fmt.Sprintf(`{"version":1,"app":"hrn:app:example.com:team","workers":[{"worker":"Alex","repo":%q,"family":%q}]}`, dir, tc.in)
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := readHostRoster(path)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
			if err == nil && got.Workers[0].Family != tc.want {
				t.Fatalf("family %q", got.Workers[0].Family)
			}
		})
	}
}
