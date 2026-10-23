//go:build !windows

package server

import (
	"errors"
	"syscall"
)

// isDiskFull reports whether err is the operating system's "no space left on
// device".
func isDiskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC)
}
