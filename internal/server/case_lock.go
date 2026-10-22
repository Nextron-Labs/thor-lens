package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/NextronSystems/thor-lens/internal/filelock"
	"github.com/rs/zerolog/log"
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
//
// Only a lock that another owner holds is an error. The lock guards against a
// second process, so it must never stop an open that would work without it:
// lockCase returns a nil lock and no error, and activation goes on, when
//   - the directory is not a case (it has no meta.json). The lock file lives
//     inside the directory, so the directory is left alone and newCaseRuntime
//     reports why it cannot be opened.
//   - the lock cannot be taken for any other reason. File systems that cannot
//     chmod or flock end up here (FAT and exFAT volumes on Linux without the
//     quiet option, network shares without a lock manager). This is logged, as
//     another process opening the same case is then not detected.
//
// A nil *filelock.Lock is safe to Close.
func lockCase(caseDir string) (*filelock.Lock, error) {
	if _, err := os.Stat(filepath.Join(caseDir, "meta.json")); err != nil {
		return nil, nil
	}
	name := filepath.Base(caseDir)
	lockPath := filepath.Join(caseDir, caseLockFileName)
	lock, err := filelock.Acquire(lockPath)
	switch {
	case err == nil:
		return lock, nil
	case errors.Is(err, filelock.ErrLocked):
		return nil, &caseOpenElsewhereError{name: name}
	default:
		log.Warn().Err(err).Str("case", name).Str("lock_file", lockPath).
			Msg("Could not take the case lock; another THOR Lens process opening this case will not be detected")
		return nil, nil
	}
}
