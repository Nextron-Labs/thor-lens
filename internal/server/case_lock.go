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

// sharedCaseLockFileName is the lock that an MCP stdio session (serve
// --mcp-stdio) holds shared for as long as it has the case open. A web service
// does not take it, so a service and any number of stdio sessions can have the
// case open at once. `thorlens import --replace` takes it exclusively, as it
// does the case lock (see lockCaseForReplacement in internal/importer), and so
// refuses a case that a stdio session has open.
const sharedCaseLockFileName = ".thorlens.shared.lock"

// caseOpenElsewhereError reports that another THOR Lens process has the case
// open.
type caseOpenElsewhereError struct {
	name string
}

func (e *caseOpenElsewhereError) Error() string {
	return fmt.Sprintf("case %s is already open by another THOR Lens process; stop that process or close the case there", e.name)
}

// caseOpenElsewhere reports whether a THOR Lens service other than this one
// has the case in caseDir open, from the case lock. It neither takes the lock
// nor writes the lock file, which keeps its modification time, the case's last
// opened time (see caseLastOpened). As lockCase does, it lets a lock that
// cannot be read pass, and logs that.
func caseOpenElsewhere(caseDir string) bool {
	lockPath := filepath.Join(caseDir, caseLockFileName)
	held, err := filelock.Held(lockPath)
	if err != nil {
		log.Warn().Err(err).Str("case", filepath.Base(caseDir)).Str("lock_file", lockPath).
			Msg("Could not read the case lock; another THOR Lens process that has this case open is not detected")
		return false
	}
	return held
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

// lockCaseShared takes the shared case lock of an MCP stdio session without
// waiting. Only a replacing import holds that lock exclusively, so that is the
// one error. As lockCase does, it locks nothing, and returns a nil lock that
// is safe to Close, for a directory without meta.json and when the lock
// cannot be taken for another reason, which is logged.
func lockCaseShared(caseDir string) (*filelock.Lock, error) {
	if _, err := os.Stat(filepath.Join(caseDir, "meta.json")); err != nil {
		return nil, nil
	}
	name := filepath.Base(caseDir)
	lockPath := filepath.Join(caseDir, sharedCaseLockFileName)
	lock, err := filelock.AcquireShared(lockPath)
	switch {
	case err == nil:
		return lock, nil
	case errors.Is(err, filelock.ErrLocked):
		return nil, fmt.Errorf("case %s is being replaced by thorlens import --replace; start the MCP stdio session again once the import has finished", name)
	default:
		log.Warn().Err(err).Str("case", name).Str("lock_file", lockPath).
			Msg("Could not take the shared case lock; import --replace of this case will not see this MCP stdio session")
		return nil, nil
	}
}
