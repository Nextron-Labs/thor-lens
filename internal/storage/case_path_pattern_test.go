package storage

import (
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// writePatternCaseEvents adds a Parquet part with one event per ID to the case
// in caseDir.
func writePatternCaseEvents(t *testing.T, caseDir string, eventIDs ...string) {
	t.Helper()
	base := time.Date(2026, 8, 23, 1, 0, 0, 0, time.UTC)
	for index, eventID := range eventIDs {
		writePopulationCacheEvents(t, caseDir, populationTestEvent(eventID, eventID, base.Add(time.Duration(index)*time.Minute),
			"MODIFIED", "HOST-A", "scan-a", "a.jsonl", int64(index+1), 50, `[]`, `{"type":"file","path":"C:\\Temp\\a.exe"}`))
	}
}

func viewEventIDs(t *testing.T, engine *DuckDBEngine) []string {
	t.Helper()
	rows, err := engine.db.Query("SELECT event_id FROM events ORDER BY event_id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ids
}

// The events view reads a case's Parquet files through a DuckDB file pattern
// built from the case path. A case or cases directory whose name holds a
// pattern character must still be read as named: "demo[1]" read the sibling
// case demo1 instead, and failed to open when there was none. The view reads
// the pattern again for every query, so a part that a receiver publishes
// later is seen as well.
func TestEventsViewReadsTheCaseDirectoryAsNamed(t *testing.T) {
	for _, test := range []struct{ casesDir, name string }{
		{"cases", "demo[1]"},
		{"cases", "demo?"},
		{"cases", "demo*"},
		{"cases", "demo[!x]"},
		{"cases[old]", "demo"},
	} {
		t.Run(filepath.Join(test.casesDir, test.name), func(t *testing.T) {
			if runtime.GOOS == "windows" && strings.ContainsAny(test.name, "?*") {
				t.Skip("Windows does not allow ? or * in folder names")
			}
			root := t.TempDir()
			casesDir := filepath.Join(root, test.casesDir)
			caseDir := filepath.Join(casesDir, test.name)
			writePatternCaseEvents(t, caseDir, "own-1")
			// Directories that the case path matches as a pattern.
			for _, sibling := range []string{"demo1", "demo-", "demoy", "demo-other"} {
				writePatternCaseEvents(t, filepath.Join(casesDir, sibling), "sibling-"+sibling)
			}
			writePatternCaseEvents(t, filepath.Join(root, "caseso", "demo"), "sibling-caseso")

			engine, err := NewDuckDBEngine(caseDir)
			if err != nil {
				t.Fatalf("NewDuckDBEngine(%q) = %v", caseDir, err)
			}
			t.Cleanup(func() { _ = engine.Close() })
			if got, want := viewEventIDs(t, engine), []string{"own-1"}; !reflect.DeepEqual(got, want) {
				t.Fatalf("events = %v, want %v", got, want)
			}
			writePatternCaseEvents(t, caseDir, "own-2")
			if got, want := viewEventIDs(t, engine), []string{"own-1", "own-2"}; !reflect.DeepEqual(got, want) {
				t.Fatalf("events after a new part = %v, want %v", got, want)
			}
		})
	}
}

// DuckDB reads every folder of the case path named key=value as a partition
// column. A case named score=5 showed every event's score as 5, hostname=x
// replaced every hostname, a month=... folder above the case every month, and
// Score=5 failed the query. Such a case is refused with an error that names
// the folder, never served with those values. A folder whose key names no
// column of the evidence, such as client=acme above the cases directory, only
// adds a column that the view does not read, and the case opens.
func TestEventsViewRefusesACasePathFolderThatNamesAColumn(t *testing.T) {
	for _, test := range []struct {
		path    string // below a temporary directory
		refused string // the folder the refusal names, "" when the case opens
	}{
		{filepath.Join("cases", "score=5"), "score=5"},
		{filepath.Join("cases", "Score=5"), "Score=5"},
		{filepath.Join("cases", "hostname=evil"), "hostname=evil"},
		{filepath.Join("cases", "score="), "score="},
		{filepath.Join("score=7", "cases", "demo"), "score=7"},
		{filepath.Join("month=2001-01-01", "cases", "demo"), "month=2001-01-01"},
		{filepath.Join("client=acme", "cases", "demo"), ""},
		{filepath.Join("cases", "a=b=c"), ""},
	} {
		t.Run(test.path, func(t *testing.T) {
			caseDir := filepath.Join(t.TempDir(), test.path)
			writePatternCaseEvents(t, caseDir, "own-1")
			engine, err := NewDuckDBEngine(caseDir)
			if err == nil {
				t.Cleanup(func() { _ = engine.Close() })
				var score float64
				var hostname, month string
				if err := engine.db.QueryRow("SELECT score, hostname, CAST(event_month AS VARCHAR) FROM events").Scan(&score, &hostname, &month); err != nil {
					t.Fatal(err)
				}
				if score != 50 || hostname != "HOST-A" || month != "2026-08-01" {
					t.Errorf("the case opened with score %v, hostname %q, month %s; want 50, HOST-A, 2026-08-01", score, hostname, month)
				}
				if test.refused != "" {
					t.Errorf("NewDuckDBEngine(%s) opened the case, want it refused for the folder %q", test.path, test.refused)
				}
				return
			}
			reason := FailureReason(err)
			if test.refused == "" || !strings.Contains(reason, `"`+test.refused+`"`) {
				t.Fatalf("NewDuckDBEngine(%s) = %v (reason %q), want a refusal that names the folder %q", test.path, err, reason, test.refused)
			}
		})
	}
}
