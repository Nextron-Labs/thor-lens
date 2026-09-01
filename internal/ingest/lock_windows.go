//go:build windows

package ingest

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// sessionLock uses a kernel byte-range lock on Windows. The owner file is
// retained for diagnostics, but ownership is tied to the open handle and is
// therefore released automatically if the receiver process terminates.
type sessionLock struct {
	file       *os.File
	overlapped windows.Overlapped
}

func acquireSessionLock(path string) (*sessionLock, error) {
	file, err := openLockNoFollow(path, 0o600)
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return nil, err
	}
	lock := &sessionLock{file: file}
	err = windows.LockFileEx(
		windows.Handle(file.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, &lock.overlapped,
	)
	if err != nil {
		_ = file.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_FAILED) {
			return nil, ErrSessionLocked
		}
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
	if _, err := file.WriteString(quoteOwner(os.Getpid(), time.Now())); err != nil {
		_ = lock.unlockAndClose()
		return nil, err
	}
	if err := file.Sync(); err != nil {
		_ = lock.unlockAndClose()
		return nil, err
	}
	return lock, nil
}

func (l *sessionLock) unlockAndClose() error {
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

func (l *sessionLock) Close() error {
	return l.unlockAndClose()
}
