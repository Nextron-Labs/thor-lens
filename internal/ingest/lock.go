package ingest

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/NextronSystems/thor-lens/internal/filelock"
)

// sessionLock is the exclusive process lock on one receiver session.
type sessionLock = filelock.Lock

// acquireSessionLock takes the session lock. When another process holds it,
// the error matches ErrSessionLocked and names the holder where it can.
func acquireSessionLock(path string) (*sessionLock, error) {
	lock, err := filelock.Acquire(path)
	if errors.Is(err, filelock.ErrLocked) {
		var locked *filelock.LockedError
		if errors.As(err, &locked) && locked.Owner != "" {
			return nil, fmt.Errorf("%w (held by %s)", ErrSessionLocked, locked.Owner)
		}
		return nil, ErrSessionLocked
	}
	return lock, err
}

// SessionLockHeld reports whether a receiver has the receive session in
// sessionDir open, from its session lock. It neither takes the lock nor
// creates or writes the lock file.
func SessionLockHeld(sessionDir string) (bool, error) {
	return filelock.Held(filepath.Join(sessionDir, sessionLockFileName))
}
