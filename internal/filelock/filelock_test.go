package filelock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

// A second Lock names the first one's owner, and each holder writes its own
// owner text.
func TestLockedErrorNamesTheHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	for round := range 2 {
		taking := time.Now()
		first, err := Acquire(path)
		if err != nil {
			t.Fatalf("round %d: Acquire() error = %v", round, err)
		}
		taken := time.Now()
		second, err := Acquire(path)
		if second != nil {
			_ = second.Close()
		}
		_ = first.Close()
		var locked *LockedError
		if !errors.As(err, &locked) {
			t.Fatalf("round %d: second Acquire() error = %v, want a *LockedError", round, err)
		}
		pid, started, _ := strings.Cut(locked.Owner, " ")
		at, parseErr := time.Parse(time.RFC3339Nano, strings.TrimPrefix(started, "started="))
		if pid != fmt.Sprintf("pid=%d", os.Getpid()) || parseErr != nil || at.Before(taking) || at.After(taken) {
			t.Fatalf("round %d: owner = %q, want this process and the time it took the lock", round, locked.Owner)
		}
	}
}

// readOwner returns only a complete owner text, as quoteOwner writes it.
func TestReadOwnerAcceptsOnlyACompleteOwnerText(t *testing.T) {
	started := time.Date(2026, 10, 27, 9, 30, 0, 500, time.UTC)
	owner := quoteOwner(4242, started)
	for _, test := range []struct {
		name, contents string
		offset         int64
		want           string
	}{
		{name: "owner text", contents: owner, want: strings.TrimSuffix(owner, "\n")},
		{name: "past a locked byte", contents: "\n" + owner, offset: 1, want: strings.TrimSuffix(owner, "\n")},
		{name: "empty", contents: ""},
		{name: "cut off", contents: strings.TrimSuffix(owner, "\n")},
		// An older Windows version wrote the text over the locked byte.
		{name: "text of an older version", contents: owner, offset: 1},
		{name: "not a pid", contents: "pid=x started=2026-10-27T09:30:00Z\n"},
		{name: "not a time", contents: "pid=4242 started=yesterday\n"},
		{name: "other text", contents: "hello\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "owner")
			if err := os.WriteFile(path, []byte(test.contents), 0o600); err != nil {
				t.Fatal(err)
			}
			file, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if got := readOwner(file, test.offset); got != test.want {
				t.Fatalf("readOwner(%q, %d) = %q, want %q", test.contents, test.offset, got, test.want)
			}
		})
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

// Held reports a lock without taking or writing it: the lock file keeps its
// owner text and modification time, and a missing lock file is not created.
func TestHeldNeitherTakesNorWritesTheLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	if held, err := Held(path); held || err != nil {
		t.Fatalf("Held() of a missing lock file = %v, %v; want false, nil", held, err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Held() created the lock file: stat error = %v", err)
	}

	lock, err := Acquire(path)
	if err != nil {
		t.Fatalf("Acquire() error = %v", err)
	}
	if held, err := Held(path); !held || err != nil {
		t.Fatalf("Held() while a Lock holds it = %v, %v; want true, nil", held, err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	// Windows lets no other handle read the locked byte, so the lock file is
	// read, and its time set, while it is free. Held takes a free lock.
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	if held, err := Held(path); held || err != nil {
		t.Fatalf("Held() after Close() = %v, %v; want false, nil", held, err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) || !info.ModTime().Equal(past) {
		t.Fatalf("lock file after Held() = %q modified %v, want %q modified %v", after, info.ModTime(), before, past)
	}
	// Held left the lock free.
	again, err := Acquire(path)
	if err != nil {
		t.Fatalf("Acquire() after Held() error = %v", err)
	}
	_ = again.Close()
}
