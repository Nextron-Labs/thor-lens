package storage

import (
	"fmt"
	"strings"
)

// partitionFolderError refuses a case whose path holds a folder that DuckDB
// would read as one of the evidence's columns. Its text tells the analyst what
// to do (see FailureReason).
type partitionFolderError struct {
	folder, column string
}

func (e *partitionFolderError) Error() string {
	return fmt.Sprintf("the folder %q in the case path would be read as the %s of every event: rename it",
		e.folder, e.column)
}

// checkPartitionFolders refuses an events directory whose path DuckDB would
// read wrongly. With hive_partitioning, DuckDB takes every folder of the path
// named key=value (one =, a key) as a column with that value, not only the
// month= folders below events: a case named score=5 showed every score as 5,
// and Score=5 failed every query. A key that names no column of the evidence
// only adds a column the view does not read, so a folder such as client=acme
// above the cases directory is harmless. pattern is the view's file pattern,
// read once more without partitions to learn the evidence's columns.
func (e *DuckDBEngine) checkPartitionFolders(eventsDir, pattern string) error {
	var folders []string
	for _, folder := range strings.FieldsFunc(eventsDir, func(r rune) bool { return r == '/' || r == '\\' }) {
		if key, _, _ := strings.Cut(folder, "="); key != "" && strings.Count(folder, "=") == 1 {
			folders = append(folders, folder)
		}
	}
	if len(folders) == 0 {
		return nil
	}
	rows, err := e.db.Query(fmt.Sprintf(
		"SELECT * FROM read_parquet('%s', hive_partitioning=false, union_by_name=true) LIMIT 0", pattern))
	if err != nil {
		return err
	}
	columns, err := rows.Columns()
	_ = rows.Close()
	if err != nil {
		return err
	}
	columns = append(columns, "month")
	for _, folder := range folders {
		key, _, _ := strings.Cut(folder, "=")
		for _, column := range columns {
			if strings.EqualFold(key, column) {
				return &partitionFolderError{folder: folder, column: column}
			}
		}
	}
	return nil
}
