// Package fileretry retries a rename or removal that Windows refuses while
// another handle holds the file open, as the receiver and the live importer
// need it.
package fileretry

import (
	"os"
	"time"
)

const (
	// retryBudget is how long Rename and Remove sleep in total before they
	// return a transient error, as long as cmd/go's robustio waits for the
	// same Windows errors.
	retryBudget = 2 * time.Second
	// maxRetryDelay caps the delay between two attempts, which starts at 1 ms
	// and doubles.
	maxRetryDelay = 100 * time.Millisecond
)

// Rename is os.Rename, retried while IsTransient accepts its error. On
// Windows, os.Rename cannot replace or move a file that another handle
// without delete sharing holds open, such as os.Open's in the live projector
// reading the manifest or a virus scanner's. That handle is closed again
// within milliseconds, so the receiver waits instead of failing the session.
func Rename(oldpath, newpath string) error {
	return Retry(func() error { return os.Rename(oldpath, newpath) }, IsTransient, time.Sleep)
}

// Remove is os.Remove, retried like Rename.
func Remove(path string) error {
	return Retry(func() error { return os.Remove(path) }, IsTransient, time.Sleep)
}

// Retry calls op until it succeeds or fails with an error that transient
// rejects. Between attempts it sleeps 1 ms, doubling up to maxRetryDelay, and
// it returns the last error once the next sleep would exceed retryBudget in
// total.
func Retry(op func() error, transient func(error) bool, sleep func(time.Duration)) error {
	delay := time.Millisecond
	var slept time.Duration
	for {
		err := op()
		if err == nil || !transient(err) || slept+delay > retryBudget {
			return err
		}
		sleep(delay)
		slept += delay
		delay = min(2*delay, maxRetryDelay)
	}
}
