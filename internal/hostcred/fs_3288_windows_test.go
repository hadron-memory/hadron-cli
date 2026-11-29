//go:build windows

package hostcred

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hadron-cli#3288 F12: on Windows the store file is opened first and the opened handle's attributes are checked:
// a directory or a reparse point at the path is refused, a regular file is read.
func TestOpenNoFollow3288ChecksTheOpenedHandle(t *testing.T) {
	dir := t.TempDir()
	reg := filepath.Join(dir, "reg")
	if err := os.WriteFile(reg, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := openNoFollow(reg)
	if err != nil {
		t.Fatalf("a regular file opens: %v", err)
	}
	_ = f.Close()
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	// hadron-cli#3321 F5: with FILE_FLAG_BACKUP_SEMANTICS the directory opens and the attribute check refuses it,
	// rather than the open failing with access denied.
	if f, err := openNoFollow(sub); err == nil {
		_ = f.Close()
		t.Fatal("a directory is refused")
	} else if !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("a directory is refused by the attribute check: %v", err)
	}
	// A missing file is a *PathError that is still ErrNotExist, as Unix answers.
	_, err = openNoFollow(filepath.Join(dir, "missing"))
	var pe *os.PathError
	if !errors.As(err, &pe) || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file is a *PathError wrapping ErrNotExist: %T %v", err, err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(reg, link); err != nil {
		t.Skipf("no symlink privilege here: %v", err)
	}
	if f, err := openNoFollow(link); err == nil || !isSymlinkErr(err) {
		if f != nil {
			_ = f.Close()
		}
		t.Fatalf("a symlink is refused as one: %v", err)
	}
}
