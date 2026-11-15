package ingest

import (
	"time"

	"github.com/NextronSystems/thor-lens/internal/fileretry"
)

// The receiver's names for the retry of renames and removals that Windows
// refuses while another handle holds the file open (see package fileretry).

func renameWithRetry(oldpath, newpath string) error { return fileretry.Rename(oldpath, newpath) }

func removeWithRetry(path string) error { return fileretry.Remove(path) }

func retryTransient(op func() error, transient func(error) bool, sleep func(time.Duration)) error {
	return fileretry.Retry(op, transient, sleep)
}

func isTransientFileError(err error) bool { return fileretry.IsTransient(err) }
