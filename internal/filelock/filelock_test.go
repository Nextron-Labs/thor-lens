package filelock

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestAcquireIsExclusiveAndReleasable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	first, err := Acquire(path)
	if err != nil {
		t.Fatalf("first Acquire() error = %v", err)
	}
	// A second Lock in the same process conflicts with the first, as another
	// process would. Acquire never waits, so a missed release cannot hang.
	if second, err := Acquire(path); !errors.Is(err, ErrLocked) {
		if second != nil {
			_ = second.Close()
		}
		_ = first.Close()
		t.Fatalf("second Acquire() error = %v, want ErrLocked", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	again, err := Acquire(path)
	if err != nil {
		t.Fatalf("Acquire() after Close() error = %v", err)
	}
	if err := again.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func TestCloseIsIdempotent(t *testing.T) {
	lock, err := Acquire(filepath.Join(t.TempDir(), "test.lock"))
	if err != nil {
		t.Fatalf("Acquire() error = %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("first Close() error = %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	var none *Lock
	if err := none.Close(); err != nil {
		t.Fatalf("Close() on a nil lock error = %v", err)
	}
}

func TestAcquireReportsOtherFailuresAsErrors(t *testing.T) {
	lock, err := Acquire(filepath.Join(t.TempDir(), "missing-directory", "test.lock"))
	if err == nil {
		_ = lock.Close()
		t.Fatal("Acquire() in a missing directory succeeded")
	}
	if errors.Is(err, ErrLocked) {
		t.Fatalf("Acquire() error = %v, a missing directory is not contention", err)
	}
}
