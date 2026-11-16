//go:build !windows && !aix && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris

package filelock

import (
	"errors"
	"os"
	"time"
)

// Lock on platforms without flock is an exclusive owner file. It is
// intentionally never stolen automatically: operators must establish that an
// owner is stale before removing it, avoiding concurrent forensic writers.
type Lock struct {
	file *os.File
	path string
}

// Acquire takes the lock on the file at path without waiting. It creates the
// file and returns a *LockedError, which matches ErrLocked, if the file
// already exists.
func Acquire(path string) (*Lock, error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if os.IsExist(err) {
		owner := ""
		if existing, openErr := os.Open(path); openErr == nil {
			owner = readOwner(existing, 0)
			_ = existing.Close()
		}
		return nil, &LockedError{Owner: owner}
	}
	if err != nil {
		return nil, err
	}
	if _, err := file.WriteString(quoteOwner(os.Getpid(), time.Now())); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return nil, err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return &Lock{file: file, path: path}, nil
}

// AcquireShared returns errors.ErrUnsupported: an owner file has one owner.
func AcquireShared(path string) (*Lock, error) {
	return nil, errors.ErrUnsupported
}

// Held reports whether another owner holds the lock on the file at path: here,
// whether the owner file exists. See the package documentation of Held.
func Held(path string) (bool, error) {
	_, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	return err == nil, err
}

// Close releases the lock and removes the owner file. It is safe to call more
// than once.
func (l *Lock) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	closeErr := l.file.Close()
	l.file = nil
	removeErr := os.Remove(l.path)
	if closeErr != nil {
		return closeErr
	}
	return removeErr
}
