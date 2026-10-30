//go:build windows

package filelock

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsLockIsKernelOwnedAndReacquirable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	first, err := Acquire(path)
	if err != nil {
		t.Fatalf("first lock: %v", err)
	}
	if second, err := Acquire(path); !errors.Is(err, ErrLocked) {
		if second != nil {
			_ = second.Close()
		}
		_ = first.Close()
		t.Fatalf("second live lock error = %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("release first lock: %v", err)
	}
	// The owner metadata file intentionally remains. Reacquisition succeeds
	// because ownership is the kernel lock, not O_EXCL file existence.
	reopened, err := Acquire(path)
	if err != nil {
		t.Fatalf("reacquire after close: %v", err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatalf("release reacquired lock: %v", err)
	}
}

// lockFirstByte locks the first byte of the file at path through a handle of
// its own, as every version of Acquire does, and returns what unlocks it.
func lockFirstByte(t *testing.T, path string) (*os.File, func()) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	overlapped := new(windows.Overlapped)
	err = windows.LockFileEx(windows.Handle(file.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, overlapped)
	if err != nil {
		_ = file.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, nil
		}
		t.Fatalf("lock the first byte: %v", err)
	}
	return file, func() {
		_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, overlapped)
		_ = file.Close()
	}
}

// The lock still covers the first byte, so older versions, which lock that
// byte, stay excluded. No other handle can read that byte; the owner text
// starts after it.
func TestWindowsOwnerTextStartsPastTheLockedByte(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	lock, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()

	if other, unlock := lockFirstByte(t, path); other != nil {
		unlock()
		t.Fatal("another handle locked the first byte while Acquire held the lock")
	}
	if _, err := os.ReadFile(path); !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		t.Fatalf("reading the lock file from another handle = %v, want ERROR_LOCK_VIOLATION", err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if owner := readOwner(file, ownerOffset); owner == "" {
		t.Fatal("no owner text past the locked byte")
	}
}

// An older version wrote its owner text from the first byte, which it holds
// locked. Acquire is excluded by it and reports no owner rather than text
// that it cannot read in full.
func TestWindowsLockHeldByAnOlderVersionHasNoOwnerText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	if err := os.WriteFile(path, []byte(quoteOwner(4242, time.Now())), 0o600); err != nil {
		t.Fatal(err)
	}
	older, unlock := lockFirstByte(t, path)
	if older == nil {
		t.Fatal("could not lock the first byte")
	}
	defer unlock()

	lock, err := Acquire(path)
	if lock != nil {
		_ = lock.Close()
	}
	var locked *LockedError
	if !errors.As(err, &locked) || locked.Owner != "" {
		t.Fatalf("Acquire() while an older version holds the lock: error = %v, want a *LockedError without an owner", err)
	}
}
