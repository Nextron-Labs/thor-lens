//go:build windows

package filelock

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// Lock uses a kernel byte-range lock on Windows. Ownership is tied to the open
// handle and is therefore released automatically if the owning process
// terminates. The lock covers the first byte of the file, as in every version,
// so that versions exclude each other. No other handle, not even one of this
// process, can read that byte while the lock is held, so the owner text
// starts after it, where a contender can read it.
type Lock struct {
	file       *os.File
	overlapped windows.Overlapped
}

// ownerOffset is where the owner text starts in a Windows lock file: past
// the locked byte, which holds a newline.
const ownerOffset = 1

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
	lock := &Lock{file: file}
	err = windows.LockFileEx(
		windows.Handle(file.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, &lock.overlapped,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_FAILED) {
			// An older version wrote its owner text over the locked byte:
			// what follows it is no owner text, and readOwner returns "".
			owner := readOwner(file, ownerOffset)
			_ = file.Close()
			return nil, &LockedError{Owner: owner}
		}
		_ = file.Close()
		return nil, err
	}
	if err := file.Truncate(0); err != nil {
		_ = lock.unlockAndClose()
		return nil, err
	}
	if _, err := file.Seek(0, 0); err != nil {
		_ = lock.unlockAndClose()
		return nil, err
	}
	if _, err := file.WriteString("\n" + quoteOwner(os.Getpid(), time.Now())); err != nil {
		_ = lock.unlockAndClose()
		return nil, err
	}
	if err := file.Sync(); err != nil {
		_ = lock.unlockAndClose()
		return nil, err
	}
	return lock, nil
}

func (l *Lock) unlockAndClose() error {
	if l == nil || l.file == nil {
		return nil
	}
	unlockErr := windows.UnlockFileEx(windows.Handle(l.file.Fd()), 0, 1, 0, &l.overlapped)
	closeErr := l.file.Close()
	l.file = nil
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}

// Close releases the lock. It is safe to call more than once.
func (l *Lock) Close() error {
	return l.unlockAndClose()
}
