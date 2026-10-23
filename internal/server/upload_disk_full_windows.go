package server

import (
	"errors"

	"golang.org/x/sys/windows"
)

// isDiskFull reports whether err is Windows' "disk full", which package
// syscall does not map onto ENOSPC.
func isDiskFull(err error) bool {
	return errors.Is(err, windows.ERROR_DISK_FULL) || errors.Is(err, windows.ERROR_HANDLE_DISK_FULL)
}
