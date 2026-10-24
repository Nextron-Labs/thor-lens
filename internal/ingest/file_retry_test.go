package ingest

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

var (
	errHeldByAnotherHandle = errors.New("held by another handle")
	errNotTransient        = errors.New("permission denied")
)

func transientForTest(err error) bool { return errors.Is(err, errHeldByAnotherHandle) }

// recordSleeps returns a sleep function that records the delays instead of
// sleeping.
func recordSleeps(delays *[]time.Duration) func(time.Duration) {
	return func(delay time.Duration) { *delays = append(*delays, delay) }
}

func TestRetryTransientWaitsUntilTheOtherHandleCloses(t *testing.T) {
	var calls int
	var slept []time.Duration
	err := retryTransient(func() error {
		calls++
		if calls <= 3 {
			return errHeldByAnotherHandle
		}
		return nil
	}, transientForTest, recordSleeps(&slept))
	if err != nil || calls != 4 {
		t.Fatalf("retryTransient = %v after %d calls, want success on the 4th", err, calls)
	}
	if want := []time.Duration{time.Millisecond, 2 * time.Millisecond, 4 * time.Millisecond}; !slices.Equal(slept, want) {
		t.Errorf("slept %v, want %v", slept, want)
	}
}

func TestRetryTransientReturnsOtherErrorsAtOnce(t *testing.T) {
	for name, results := range map[string][]error{
		"first attempt":           {errNotTransient},
		"after a transient error": {errHeldByAnotherHandle, errNotTransient},
	} {
		t.Run(name, func(t *testing.T) {
			var calls int
			var slept []time.Duration
			err := retryTransient(func() error {
				calls++
				return results[calls-1]
			}, transientForTest, recordSleeps(&slept))
			if !errors.Is(err, errNotTransient) || calls != len(results) || len(slept) != len(results)-1 {
				t.Errorf("retryTransient = %v after %d calls and %d sleeps, want the error after %d calls",
					err, calls, len(slept), len(results))
			}
		})
	}
}

func TestRetryTransientGivesUpAfterItsBudget(t *testing.T) {
	var calls int
	var slept []time.Duration
	err := retryTransient(func() error {
		calls++
		return errHeldByAnotherHandle
	}, transientForTest, recordSleeps(&slept))
	if !errors.Is(err, errHeldByAnotherHandle) {
		t.Fatalf("retryTransient = %v, want the last transient error", err)
	}
	var total time.Duration
	for _, delay := range slept {
		if delay > maxFileRetryDelay {
			t.Errorf("slept %v at once, want at most %v", delay, maxFileRetryDelay)
		}
		total += delay
	}
	if total > fileRetryBudget || total <= fileRetryBudget-maxFileRetryDelay {
		t.Errorf("slept %v in total, want just under %v", total, fileRetryBudget)
	}
	if calls != len(slept)+1 {
		t.Errorf("%d calls for %d sleeps, want one more call than sleeps", calls, len(slept))
	}
}

// Only a Windows sharing conflict clears by waiting. Elsewhere a failed rename
// or removal fails at once, as before.
func TestPermissionAndMissingFileErrorsAreNotTransient(t *testing.T) {
	for _, err := range []error{
		&os.LinkError{Op: "rename", Old: "old", New: "new", Err: syscall.EACCES},
		&os.PathError{Op: "remove", Path: "path", Err: syscall.ENOENT},
		os.ErrPermission,
		os.ErrNotExist,
	} {
		if isTransientFileError(err) {
			t.Errorf("isTransientFileError(%v) = true, want false", err)
		}
	}
}

func TestRenameAndRemoveWithRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	moved := path + ".moved"
	if err := renameWithRetry(path, moved); err != nil {
		t.Fatalf("renameWithRetry: %v", err)
	}
	if contents, err := os.ReadFile(moved); err != nil || string(contents) != "contents" {
		t.Fatalf("renamed file = %q, %v", contents, err)
	}
	if err := removeWithRetry(moved); err != nil {
		t.Fatalf("removeWithRetry: %v", err)
	}
	if err := removeWithRetry(moved); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("removeWithRetry of a missing file = %v, want os.ErrNotExist", err)
	}
	if err := renameWithRetry(moved, path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("renameWithRetry of a missing file = %v, want os.ErrNotExist", err)
	}
}
