//go:build !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package ingest

import "os"

func rejectExistingSymlink(path string) error {
	info, err := os.Lstat(path)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return os.ErrPermission
	}
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func openAppendNoFollow(path string, mode os.FileMode) (*os.File, error) {
	if err := rejectExistingSymlink(path); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, mode)
}

func openWriteNoFollow(path string, mode os.FileMode) (*os.File, error) {
	if err := rejectExistingSymlink(path); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_WRONLY, mode)
}

// openCreateNoFollow opens path for writing at offsets, creating it if it
// does not exist, without truncating it.
func openCreateNoFollow(path string, mode os.FileMode) (*os.File, error) {
	if err := rejectExistingSymlink(path); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE, mode)
}

// Some platforms do not support opening/fsyncing directories. Atomic rename
// still protects manifest contents; directory-entry fsync is best-effort there.
func syncDirectory(string) error { return nil }
