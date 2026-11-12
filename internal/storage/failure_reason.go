package storage

import (
	"errors"
	"strings"

	"github.com/marcboeker/go-duckdb"
	"github.com/mattn/go-sqlite3"
)

// ReasonDiskFull is FailureReason's text for a full disk.
const ReasonDiskFull = "the disk is full"

// FailureReason names, in an analyst's words, a storage failure that the
// analyst can do something about: a full disk, a lock another program holds, a
// file that cannot be read or written, a database of a newer build. It is ""
// for any other error, whose text only means something to a developer.
//
// The drivers' own text is not an answer: it can hold absolute paths and SQL.
func FailureReason(err error) string {
	var tooNew *annotationSchemaTooNewError
	if errors.As(err, &tooNew) {
		return tooNew.Error()
	}
	var partitionFolder *partitionFolderError
	if errors.As(err, &partitionFolder) {
		return partitionFolder.Error()
	}
	var sqliteErr sqlite3.Error
	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code {
		case sqlite3.ErrFull:
			return ReasonDiskFull
		case sqlite3.ErrBusy, sqlite3.ErrLocked:
			return "another program is holding a lock on the case database"
		case sqlite3.ErrReadonly, sqlite3.ErrPerm:
			return "the case database is read-only"
		case sqlite3.ErrIoErr, sqlite3.ErrCantOpen, sqlite3.ErrCorrupt, sqlite3.ErrNotADB:
			return "the case database cannot be read"
		}
		return ""
	}
	var duckErr *duckdb.Error
	if errors.As(err, &duckErr) {
		return duckDBFailureReason(duckErr)
	}
	return ""
}

// duckDBFailureReason reads a DuckDB error. DuckDB has one type for every input
// and output failure, so only the text tells them apart.
func duckDBFailureReason(failure *duckdb.Error) string {
	text := strings.ToLower(failure.Msg)
	switch {
	case strings.Contains(text, "no space left"), strings.Contains(text, "not enough space"):
		return ReasonDiskFull
	case strings.Contains(text, "permission denied"), strings.Contains(text, "access is denied"):
		return "permission denied on a case evidence file"
	case failure.Type == duckdb.ErrorTypeIO,
		failure.Type == duckdb.ErrorTypeInvalidInput && strings.Contains(text, "parquet"):
		return "a case evidence file cannot be read"
	}
	return ""
}
