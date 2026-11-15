//go:build !windows

package ingest

import (
	"errors"
	"syscall"
)

// IsDiskFull reports whether err is the operating system's "no space left on
// device".
func IsDiskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC)
}
