package server

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

const (
	// uploadStagingDir holds one upload-* directory per browser import, in the
	// cases directory.
	uploadStagingDir = ".uploads"
	// uploadStagingPattern is the os.MkdirTemp pattern of a browser upload.
	uploadStagingPattern = "upload-*"
	// removalTombstonePrefix starts the name a case is renamed to while it is
	// being removed.
	removalTombstonePrefix = ".thorlens-removing-"
)

// staleStagingAge is how long staging must have gone unwritten before a
// starting service removes it.
//
// Staging is what a browser upload (.uploads/upload-*), a case import
// (.<case>.import-*, see importer.Run) or a case removal
// (.thorlens-removing-*) writes before it is done. The process that writes it
// removes it when it finishes or fails, but not when it is stopped or dies.
//
// Nothing shows whether staging is still in use. The case lock is taken per
// case and only while the case is open. A second service on another port can
// share the cases directory, and `thorlens import` writes .<case>.import-*
// there without a lock. Removing the staging of an import that is still
// running could publish a case with missing events, because the Parquet writer
// recreates the directories it writes to. A running upload or import writes to
// its staging far more often than once a day.
const staleStagingAge = 24 * time.Hour

// sweepStaleStaging removes the staging in casesDir that nothing has written to
// for staleStagingAge. Problems are logged and never stop the service.
func sweepStaleStaging(casesDir string, now time.Time) {
	for _, path := range stagingDirectories(casesDir) {
		lastWrite, size, err := stagingActivity(path)
		if err != nil {
			log.Warn().Err(err).Str("path", path).Msg("Could not inspect leftover staging")
			continue
		}
		if idle := now.Sub(lastWrite); idle < staleStagingAge {
			log.Info().Str("path", path).Int64("bytes", size).Time("last_write", lastWrite).
				Msg("Keeping leftover staging: it may still be in use; a start removes it once it has gone a day without writes")
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			log.Warn().Err(err).Str("path", path).Int64("bytes", size).Msg("Could not remove stale staging")
			continue
		}
		log.Info().Str("path", path).Int64("bytes", size).Time("last_write", lastWrite).
			Msg("Removed staging left by an interrupted upload, import or case removal")
	}
}

// stagingDirectories lists the staging directories in casesDir. Links are not
// staging and are skipped.
func stagingDirectories(casesDir string) []string {
	var paths []string
	entries, err := os.ReadDir(casesDir)
	if err != nil && !os.IsNotExist(err) {
		log.Warn().Err(err).Str("cases_dir", casesDir).Msg("Could not look for leftover staging")
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() && (isImportStagingName(name) || isRemovalTombstoneName(name)) {
			paths = append(paths, filepath.Join(casesDir, name))
		}
	}

	uploadRoot := filepath.Join(casesDir, uploadStagingDir)
	uploads, err := os.ReadDir(uploadRoot)
	if err != nil && !os.IsNotExist(err) {
		log.Warn().Err(err).Str("upload_dir", uploadRoot).Msg("Could not look for leftover uploads")
	}
	uploadPrefix := strings.TrimSuffix(uploadStagingPattern, "*")
	for _, entry := range uploads {
		name := entry.Name()
		if entry.IsDir() && strings.HasPrefix(name, uploadPrefix) && isTempSuffix(name[len(uploadPrefix):]) {
			paths = append(paths, filepath.Join(uploadRoot, name))
		}
	}
	return paths
}

// isImportStagingName reports whether name is .<case>.import-<random>, the
// staging directory of importer.Run. A case kept by a replacing import
// (.replaced-<case>-<time>) never matches.
func isImportStagingName(name string) bool {
	const marker = ".import-"
	index := strings.LastIndex(name, marker)
	return index > 1 && name[0] == '.' && isTempSuffix(name[index+len(marker):])
}

func isRemovalTombstoneName(name string) bool {
	return len(name) > len(removalTombstonePrefix) && strings.HasPrefix(name, removalTombstonePrefix)
}

// isTempSuffix reports whether s is what os.MkdirTemp puts in place of the
// "*": a non-empty run of decimal digits.
func isTempSuffix(s string) bool {
	if s == "" {
		return false
	}
	for _, character := range s {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

// stagingActivity returns the newest modification time in the tree at root,
// root included, and the size of its files. Links are not followed.
func stagingActivity(root string) (time.Time, int64, error) {
	var lastWrite time.Time
	var size int64
	err := filepath.WalkDir(root, func(_ string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.ModTime().After(lastWrite) {
			lastWrite = info.ModTime()
		}
		if info.Mode().IsRegular() {
			size += info.Size()
		}
		return nil
	})
	return lastWrite, size, err
}
