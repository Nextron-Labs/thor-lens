package ingest

import (
	"os"
	"time"
)

const (
	// fileRetryBudget is how long renameWithRetry and removeWithRetry sleep in
	// total before they return a transient error, as long as cmd/go's
	// robustio waits for the same Windows errors.
	fileRetryBudget = 2 * time.Second
	// maxFileRetryDelay caps the delay between two attempts, which starts at
	// 1 ms and doubles.
	maxFileRetryDelay = 100 * time.Millisecond
)

// renameWithRetry is os.Rename, retried while isTransientFileError accepts
// its error. On Windows, os.Rename cannot replace or move a file that
// another handle without delete sharing holds open, such as os.Open's in the
// live projector reading the manifest or a virus scanner's. That handle is
// closed again within milliseconds, so the receiver waits instead of failing
// the session.
func renameWithRetry(oldpath, newpath string) error {
	return retryTransient(func() error { return os.Rename(oldpath, newpath) }, isTransientFileError, time.Sleep)
}

// removeWithRetry is os.Remove, retried like renameWithRetry.
func removeWithRetry(path string) error {
	return retryTransient(func() error { return os.Remove(path) }, isTransientFileError, time.Sleep)
}

// retryTransient calls op until it succeeds or fails with an error that
// transient rejects. Between attempts it sleeps 1 ms, doubling up to
// maxFileRetryDelay, and it returns the last error once the next sleep would
// exceed fileRetryBudget in total.
func retryTransient(op func() error, transient func(error) bool, sleep func(time.Duration)) error {
	delay := time.Millisecond
	var slept time.Duration
	for {
		err := op()
		if err == nil || !transient(err) || slept+delay > fileRetryBudget {
			return err
		}
		sleep(delay)
		slept += delay
		delay = min(2*delay, maxFileRetryDelay)
	}
}
