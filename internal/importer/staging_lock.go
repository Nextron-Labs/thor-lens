package importer

import (
	"os"
	"path/filepath"

	"github.com/NextronSystems/thor-lens/internal/filelock"
	"github.com/rs/zerolog/log"
)

// StagingLockFileName is the lock that the writer of a staging directory holds
// in it for as long as it works there: an import (Run) in its
// .<case>.import-* directory, a browser upload in its .uploads/upload-*
// directory until its import has finished. The kernel releases it when the
// writer ends, however it ends. The start-up sweep of a service
// (sweepStaleStaging in internal/server) keeps staging whose lock is held,
// however long nothing has written to it, so a suspended import keeps its
// staging.
const StagingLockFileName = ".thorlens-staging.lock"

// LockStaging takes the staging lock in dir, a staging directory that the
// caller has just created. A lock that cannot be taken, as on a file system
// without locks, is logged, and LockStaging returns nil, which is safe to
// Close: the sweep then keeps the staging by its age alone.
func LockStaging(dir string) *filelock.Lock {
	lockPath := filepath.Join(dir, StagingLockFileName)
	lock, err := filelock.Acquire(lockPath)
	if err != nil {
		log.Warn().Err(err).Str("lock_file", lockPath).
			Msg("Could not lock the staging directory; a THOR Lens service that starts meanwhile keeps it only while it has been written to in the last day")
		return nil
	}
	return lock
}

// StagingInUse reports whether the writer of the staging directory dir holds
// its staging lock. A directory without the lock file is not in use by this
// measure.
func StagingInUse(dir string) (bool, error) {
	return filelock.Held(filepath.Join(dir, StagingLockFileName))
}

// releaseStagingLock lets go of the staging lock of an import that is about to
// publish stageDir and deletes the lock file, which the case must not keep.
// The lock is released first because Windows cannot delete an open file, nor
// rename a directory with an open file in it. Until the publishing rename the
// staging is then kept by its age: it has just been written.
func releaseStagingLock(lock *filelock.Lock, stageDir string) {
	_ = lock.Close()
	lockPath := filepath.Join(stageDir, StagingLockFileName)
	if err := os.Remove(lockPath); err != nil && !os.IsNotExist(err) {
		log.Warn().Err(err).Str("lock_file", lockPath).
			Msg("Could not delete the staging lock file; the imported case keeps it, which does no harm")
		return
	}
	// The removal is part of the case that the rename publishes. Should it be
	// lost in a crash, the case keeps the lock file, which does no harm.
	_ = syncLiveImportDirectory(stageDir)
}
