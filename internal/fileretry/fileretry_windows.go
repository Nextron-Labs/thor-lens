//go:build windows

package fileretry

import (
	"errors"

	"golang.org/x/sys/windows"
)

// IsTransient reports whether a rename or removal failed because another
// handle holds the file open without sharing delete access. The conflict
// clears when that handle is closed.
func IsTransient(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
}
