//go:build windows

package filelock

import (
	"errors"
	"path/filepath"
	"testing"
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
