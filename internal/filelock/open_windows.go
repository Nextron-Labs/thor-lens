//go:build windows

package filelock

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

func openLockNoFollow(path string, mode os.FileMode) (*os.File, error) {
	if err := rejectExistingSymlink(path); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE, mode)
}
