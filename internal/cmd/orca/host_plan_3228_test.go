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
