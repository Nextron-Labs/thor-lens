package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

// Every histogram bucket reports the latest timestamp inside it, after the
// request's filters and at the stored precision. The Timeline's range presets
// count back from it, because a month or year bucket ends long after the
// evidence in it.
func TestHistogramBucketsReportLatestTimestampInsideEachBucket(t *testing.T) {
	handler := newLatestTimestampHandler(t)
	const september, october = "2026-09-01T00:00:00Z", "2026-10-01T00:00:00Z"
	tests := []struct {
		name  string
		query string
		want  map[string]string
	}{
		{"no filter", "", map[string]string{
			september: "2026-09-20T12:00:00.25Z",
			october:   "2026-10-15T11:00:00.5Z",
		}},
		{"object type filter", "&object_types=file", map[string]string{
			september: "2026-09-20T12:00:00.25Z",
			october:   "2026-10-15T09:30:00.123456789Z",
		}},
		{"explicit end inside the bucket", "&to=2026-10-10T00:00:00", map[string]string{
			september: "2026-09-20T12:00:00.25Z",
			october:   "2026-10-03T08:00:00.000000001Z",
		}},
	}
	endpoints := []struct {
		path   string
		handle http.HandlerFunc
	}{
		{"/api/buckets", handler.HandleBuckets},
		{"/api/buckets-by-type", handler.HandleBucketsByType},
		{"/api/buckets-by-score", handler.HandleBucketsByScore},
	}
	for _, endpoint := range endpoints {
		for _, tt := range tests {
			t.Run(strings.TrimPrefix(endpoint.path, "/api/")+"/"+tt.name, func(t *testing.T) {
				var buckets []struct {
					Bucket   string `json:"bucket"`
					LatestTs string `json:"latest_ts"`
				}
				getJSON(t, endpoint.handle, endpoint.path+"?bucket=month"+tt.query, &buckets)
				got := make(map[string]string, len(buckets))
				for _, bucket := range buckets {
					got[bucket.Bucket] = bucket.LatestTs
				}
				if len(got) != len(tt.want) {
					t.Fatalf("buckets = %v, want %v", got, tt.want)
				}
				for bucket, want := range tt.want {
					if got[bucket] != want {
						t.Errorf("bucket %s latest_ts = %q, want %q", bucket, got[bucket], want)
					}
				}
			})
		}
	}
}

// newLatestTimestampHandler imports three file timestamps and one later
// process start, all with sub-second precision, spread over two months.
func newLatestTimestampHandler(t *testing.T) *APIHandler {
	t.Helper()
	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	logPath := filepath.Join(dir, "audit.jsonl")
	lines := []string{
		`{"id":"file:C:\\Temp\\a.exe","object":{"type":"file","path":"C:\\Temp\\a.exe"},"timestamps":{"MODIFIED":"2026-10-15T09:30:00.123456789Z"}}`,
		`{"id":"file:C:\\Temp\\b.exe","object":{"type":"file","path":"C:\\Temp\\b.exe"},"timestamps":{"MODIFIED":"2026-10-03T08:00:00.000000001Z"}}`,
		`{"id":"file:C:\\Temp\\c.exe","object":{"type":"file","path":"C:\\Temp\\c.exe"},"timestamps":{"MODIFIED":"2026-09-20T12:00:00.25Z"}}`,
		`{"id":"process-start:svchost","object":{"type":"process start","process":"C:\\Windows\\System32\\svchost.exe","start_times":["2026-10-15T11:00:00.5Z"]},"timestamps":{},"references":[]}`,
	}
	if err := os.WriteFile(logPath, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if _, err := importer.Run(importer.Config{
		LogPaths:  []string{logPath},
		CaseName:  "latest-timestamp",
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
