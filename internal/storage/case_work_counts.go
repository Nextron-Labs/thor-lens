package storage

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

// CaseWorkCounts is the work saved in a case besides its evidence: what
// deleting the case destroys that no import brings back.
type CaseWorkCounts struct {
	Tags      int64 `json:"tags"`
	Comments  int64 `json:"comments"`
	Verdicts  int64 `json:"verdicts"`
	Bookmarks int64 `json:"bookmarks"`
	AgentRuns int64 `json:"agent_runs"`
}

// ReadCaseWorkCounts counts the work saved in the case in caseDir: the tags,
// comments and bookmarks of analysts and agents, the analyst's verdicts and
// the agent runs. Deleted comments, and the tag and comment that record a
// verdict, do not count. It opens the case's SQLite files read-only, and only
// those that exist: it migrates and writes nothing, so it leaves a case as an
// older version wrote it. A table a database does not have yet counts nothing.
// Call it only for a case that no process has open (see readSQLiteReadOnly).
func ReadCaseWorkCounts(caseDir string) (CaseWorkCounts, error) {
	var counts CaseWorkCounts
	err := readSQLiteReadOnly(filepath.Join(caseDir, "annotations.sqlite"), func(db *sql.DB) error {
		var err error
		if counts.Tags, err = countRows(db, "tags",
			`SELECT COUNT(*) FROM tags WHERE NOT (category = ? AND tag = ? COLLATE NOCASE)`,
			AnnotationCategoryHuman, ReservedCaseDispositionTag); err != nil {
			return err
		}
		live := "1"
		var deletion int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('comments') WHERE name = 'deleted_at'`).Scan(&deletion); err != nil {
			return err
		}
		if deletion > 0 {
			live = "deleted_at IS NULL"
		}
		verdictComments := "0"
		if exists, err := tableExists(db, "case_dispositions"); err != nil {
			return err
		} else if exists {
			verdictComments = caseDecisionComment
		}
		if counts.Comments, err = countRows(db, "comments",
			`SELECT COUNT(*) FROM comments WHERE `+live+` AND NOT (`+verdictComments+`)`); err != nil {
			return err
		}
		if counts.Verdicts, err = countRows(db, "case_dispositions",
			`SELECT COUNT(*) FROM case_dispositions WHERE status <> ?`, CaseDispositionActive); err != nil {
			return err
		}
		counts.Bookmarks, err = countRows(db, "bookmarks", `SELECT COUNT(*) FROM bookmarks`)
		return err
	})
	if err != nil {
		return CaseWorkCounts{}, fmt.Errorf("count annotations: %w", err)
	}
	// The agent status store (package agents/status) keeps its runs here.
	err = readSQLiteReadOnly(filepath.Join(caseDir, "agent_status.sqlite"), func(db *sql.DB) error {
		var err error
		counts.AgentRuns, err = countRows(db, "agent_runs", `SELECT COUNT(*) FROM agent_runs`)
		return err
	})
	if err != nil {
		return CaseWorkCounts{}, fmt.Errorf("count agent runs: %w", err)
	}
	return counts, nil
}

// readSQLiteReadOnly calls read with the SQLite database at path opened
// read-only, when the file exists.
func readSQLiteReadOnly(path string, read func(*sql.DB) error) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	// mode and immutable are URI parameters: go-sqlite3 passes them on only in
	// a file: URI. A read-only connection to a database in WAL mode creates
	// its -wal and -shm files. With nothing waiting in a write-ahead log (the
	// stores checkpoint it when they close), the file holds all data and is
	// read as it is, which creates nothing.
	params := "mode=ro"
	if wal, err := os.Lstat(path + "-wal"); os.IsNotExist(err) || (err == nil && wal.Size() == 0) {
		params += "&immutable=1"
	}
	dsn := "file:" + (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath() + "?" + params + "&_busy_timeout=5000"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	return read(db)
}

func tableExists(db *sql.DB, table string) (bool, error) {
	var count int
	err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&count)
	return count > 0, err
}

// countRows runs query, a COUNT on table, or counts nothing when the database
// has no such table.
func countRows(db *sql.DB, table, query string, args ...any) (int64, error) {
	exists, err := tableExists(db, table)
	if err != nil || !exists {
		return 0, err
	}
	var count int64
	err = db.QueryRow(query, args...).Scan(&count)
	return count, err
}
