//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package filelock

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Lock is a held lock. The kernel releases it when the file is closed or the
// process dies.
type Lock struct {
	file *os.File
}

// Acquire takes the lock on the file at path without waiting. It creates the
// file if needed and returns a *LockedError, which matches ErrLocked, if
// another owner holds the lock.
func Acquire(path string) (*Lock, error) {
	file, err := openLockNoFollow(path, 0o600)
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			// flock is advisory: the holder's owner text can be read.
			owner := readOwner(file, 0)
			_ = file.Close()
			return nil, &LockedError{Owner: owner}
		}
		_ = file.Close()
		return nil, err
	}
	if err := file.Truncate(0); err != nil {
		_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
		_ = file.Close()
		return nil, err
	}
	if _, err := file.WriteString(quoteOwner(os.Getpid(), time.Now())); err != nil {
		_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
		_ = file.Close()
		return nil, err
	}
	if err := file.Sync(); err != nil {
		_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
		_ = file.Close()
		return nil, err
	}
	return &Lock{file: file}, nil
}

// AcquireShared takes a shared lock on the file at path without waiting. It
// creates the file if needed, leaves its content alone, and returns a
// *LockedError, which matches ErrLocked, if an owner holds the lock through
// Acquire.
func AcquireShared(path string) (*Lock, error) {
	file, err := openLockNoFollow(path, 0o600)
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_SH|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			owner := readOwner(file, 0)
			_ = file.Close()
			return nil, &LockedError{Owner: owner}
		}
		_ = file.Close()
		return nil, err
	}
	return &Lock{file: file}, nil
}

// Held reports whether another owner holds the lock on the file at path. See
// the package documentation of Held.
func Held(path string) (bool, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if errors.Is(err, unix.ENOENT) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer unix.Close(fd)
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return true, nil
		}
		return false, err
	}
	return false, unix.Flock(fd, unix.LOCK_UN)
}

// Close releases the lock. It is safe to call more than once.
func (l *Lock) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	unlockErr := unix.Flock(int(l.file.Fd()), unix.LOCK_UN)
	closeErr := l.file.Close()
	l.file = nil
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}
