//go:build windows

package team

import (
	"errors"

	"golang.org/x/sys/windows"
)

// platformNoHardLinks: CreateHardLink on a volume without hard links (FAT, exFAT) answers ERROR_INVALID_FUNCTION,
// and some network redirectors ERROR_NOT_SUPPORTED (hadron-cli#3288 S-1).
func platformNoHardLinks(err error) bool {
	return errors.Is(err, windows.ERROR_INVALID_FUNCTION) || errors.Is(err, windows.ERROR_NOT_SUPPORTED)
}
