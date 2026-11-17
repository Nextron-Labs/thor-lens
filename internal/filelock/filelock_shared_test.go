//go:build windows || aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package filelock

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Any number of shared owners hold the lock at once; the exclusive lock waits
// for the last of them, and shared owners wait for the exclusive one.
func TestSharedLocksExcludeOnlyTheExclusiveLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	first, err := AcquireShared(path)
	if err != nil {
		t.Fatalf("first AcquireShared() error = %v", err)
	}
	second, err := AcquireShared(path)
	if err != nil {
		_ = first.Close()
		t.Fatalf("second AcquireShared() error = %v", err)
	}
	if held, err := Held(path); !held || err != nil {
		t.Errorf("Held() with shared owners = %v, %v; want true, nil", held, err)
	}
	for _, release := range []*Lock{first, second} {
		if lock, err := Acquire(path); !errors.Is(err, ErrLocked) {
			if lock != nil {
				_ = lock.Close()
			}
			t.Fatalf("Acquire() with a shared owner: error = %v, want ErrLocked", err)
		}
		if err := release.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}
	}

	exclusive, err := Acquire(path)
	if err != nil {
		t.Fatalf("Acquire() after the shared owners let go: %v", err)
	}
	if shared, err := AcquireShared(path); !errors.Is(err, ErrLocked) {
		if shared != nil {
			_ = shared.Close()
		}
		_ = exclusive.Close()
		t.Fatalf("AcquireShared() with an exclusive owner: error = %v, want ErrLocked", err)
	}
	if err := exclusive.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	shared, err := AcquireShared(path)
	if err != nil {
		t.Fatalf("AcquireShared() after the exclusive owner let go: %v", err)
	}
	_ = shared.Close()
}

// A shared owner leaves the owner text of the last exclusive owner as it is.
func TestAcquireSharedLeavesTheFileAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	exclusive, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = exclusive.Close()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := AcquireShared(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := shared.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("lock file after a shared owner = %q, %v; want %q", after, err, before)
	}
}
