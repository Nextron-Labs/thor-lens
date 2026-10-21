package ingest

import (
	"errors"

	"github.com/NextronSystems/thor-lens/internal/filelock"
)

// sessionLock is the exclusive process lock on one receiver session.
type sessionLock = filelock.Lock

func acquireSessionLock(path string) (*sessionLock, error) {
	lock, err := filelock.Acquire(path)
	if errors.Is(err, filelock.ErrLocked) {
		return nil, ErrSessionLocked
	}
	return lock, err
}
