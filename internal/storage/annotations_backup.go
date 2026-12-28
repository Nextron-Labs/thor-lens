package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// backupAnnotationsBeforeUpgrade copies the annotations database of caseDir,
// as it was at schema version from, to a file next to it and returns the
// file's path. migrate calls it with the upgrade done but not committed: db
// then reads the last committed state on another connection, and an upgrade
// that fails, or that read-only storage refuses, leaves no backup behind.
//
// The name does not start with "annotations.sqlite", because restoring a case
// begins with deleting annotations.sqlite* (docs/operations.md).
func backupAnnotationsBeforeUpgrade(db *sql.DB, caseDir string, from int) (path string, err error) {
	source, err := os.Stat(filepath.Join(caseDir, "annotations.sqlite"))
	if err != nil {
		return "", err
	}
	path, err = unusedBackupPath(caseDir, from, time.Now())
	if err != nil {
		return "", err
	}
	// The copy gets its name once it is complete and on disk.
	partial := path + ".partial"
	if err := os.Remove(partial); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(partial)
		}
	}()
	// VACUUM INTO reads the write-ahead log too and keeps user_version.
	if _, err := db.Exec("VACUUM INTO ?", partial); err != nil {
		return "", err
	}
	if err := os.Chmod(partial, source.Mode().Perm()); err != nil {
		return "", err
	}
	file, err := os.OpenFile(partial, os.O_RDWR, 0)
	if err != nil {
		return "", err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return "", err
	}
	if err := os.Rename(partial, path); err != nil {
		return "", err
	}
	return path, nil
}

// unusedBackupPath names a backup by schema version and time. An analyst who
// went back to an older build and upgrades again gets another backup; none is
// ever replaced.
func unusedBackupPath(caseDir string, version int, now time.Time) (string, error) {
	base := fmt.Sprintf("annotations-backup-v%d-%s", version, now.UTC().Format("20060102T150405Z"))
	for n := 1; ; n++ {
		name := base + ".sqlite"
		if n > 1 {
			name = fmt.Sprintf("%s-%d.sqlite", base, n)
		}
		path := filepath.Join(caseDir, name)
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return path, nil
		} else if err != nil {
			return "", err
		}
	}
}

// hasTables reports whether the database holds any table. The file of a new
// case has none, and nothing to back up.
func hasTables(db sqlExecutor) (bool, error) {
	var count int
	err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'").Scan(&count)
	return count > 0, err
}
