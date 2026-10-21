package server

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/NextronSystems/thor-lens/internal/filelock"
)

// caseLockFileName is the advisory lock that a THOR Lens service holds on a case
// directory for as long as it has the case open. On Unix and Windows the kernel
// releases it when the service closes the case or dies, so the file stays behind
// and is never stale.
const caseLockFileName = ".thorlens.lock"

// caseOpenElsewhereError reports that another THOR Lens process has the case
// open.
type caseOpenElsewhereError struct {
	name string
}

func (e *caseOpenElsewhereError) Error() string {
	return fmt.Sprintf("case %s is already open by another THOR Lens process; stop that process or deactivate the case there", e.name)
}

// lockCase takes the process lock on a case directory without waiting. Opening
// a case marks every pending and running agent run in it as interrupted by a
// previous service process, which is only true when no other process has the
// case open, so the lock has to be held before anything is opened.
func lockCase(caseDir string) (*filelock.Lock, error) {
	lock, err := filelock.Acquire(filepath.Join(caseDir, caseLockFileName))
	if errors.Is(err, filelock.ErrLocked) {
		return nil, &caseOpenElsewhereError{name: filepath.Base(caseDir)}
	}
	if err != nil {
		return nil, fmt.Errorf("lock case %s: %w", filepath.Base(caseDir), err)
	}
	return lock, nil
}
