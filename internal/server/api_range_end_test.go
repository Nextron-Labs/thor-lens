package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

// The histogram selects a bucket with an inclusive end. THOR timestamps carry
// fractional seconds, so an end at whole-second precision drops the events in
// the bucket's last second that the bar counts. The web client therefore sends
// the end with nine fraction digits; these tests pin that the server keeps
// that precision through validation, the explicit range bounds and every view.
func TestInclusiveRangeEndKeepsSubSecondEvents(t *testing.T) {
	handler := newSubSecondRangeHandler(t)

	var perDay []storage.Bucket
	getJSON(t, handler.HandleBuckets, "/api/buckets?bucket=day", &perDay)
	var lastDay int64
	for _, bucket := range perDay {
		if strings.HasPrefix(bucket.Bucket, "2026-03-31") {
			lastDay += bucket.Count
		}
	}
	if lastDay != 3 {
		t.Fatalf("2026-03-31 day bucket counts %d events, want 3 (%+v)", lastDay, perDay)
	}

	for _, test := range []struct {
		name  string
		query string
		want  int64
	}{
		{"whole case", "", 4},
		{"day ending at the start of its last second", "from=2026-03-31T00:00:00&to=2026-03-31T23:59:59", 2},
		{"day ending at the last nanosecond", "from=2026-03-31T00:00:00&to=2026-03-31T23:59:59.999999999", 3},
		{"day ending at the last nanosecond in UTC", "from=2026-03-31T00:00:00Z&to=2026-03-31T23:59:59.999999999Z", 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			requireEventViews(t, handler, test.query, test.want)
		})
	}
}

// newSubSecondRangeHandler imports three events on 2026-03-31 UTC, the last
// one half a second before midnight and written with a THOR-style offset, and
// one event at the start of the next day (and month).
func newSubSecondRangeHandler(t *testing.T) *APIHandler {
	t.Helper()
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "audit.jsonl")
	var log strings.Builder
	for i, ts := range []string{
		"2026-03-31T00:00:00Z",
		"2026-03-31T12:00:00Z",
		"2026-04-01T01:59:59.5+02:00",
		"2026-04-01T00:00:00Z",
	} {
		fmt.Fprintf(&log, `{"id":"file:C:\\Temp\\file-%d.exe","object":{"type":"file","path":"C:\\Temp\\file-%d.exe"},"timestamps":{"MODIFIED":%q},"reasons":[{"signature":{"score":70}}]}`+"\n", i, i, ts)
	}
	if err := os.WriteFile(logPath, []byte(log.String()), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if _, err := importer.Run(importer.Config{
		LogPaths:  []string{logPath},
		CaseName:  "sub-second-range",
		CaseDir:   caseDir,
		EventsDir: filepath.Join(caseDir, "events"),
		Workers:   1,
	}); err != nil {
		t.Fatalf("import fixture: %v", err)
	}
	query, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	t.Cleanup(func() { _ = query.Close() })
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = annotations.Close() })
	return NewAPIHandler(query, annotations, caseDir, nil)
}
