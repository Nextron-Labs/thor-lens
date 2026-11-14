package importer

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// testdata/live-single-row-group holds a live case as the live importer of
// c4dfbdcc wrote it, before it split a month's rows into row groups by a byte
// budget: each month segment of a batch is one row group. The spool next to
// it is named the way that receiver named spools, by 64 bits of the scan's
// digest. Revision 1 holds the first two records, revision 2 the other two:
// a record with start times in two months and a cut-off record, which is a
// diagnostic. The batch IDs are SHA-256 digests of the encoded batch
// metadata, so the case recovers only while that encoding still verifies
// byte for byte.
const (
	fixtureCase    = "single-row-group"
	fixtureSession = "session-single-row-group"
	fixtureSpool   = "HOST-A_scan-a_73e053095b39a970.jsonl"
)

var fixtureRecords = []string{
	`{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:41:35Z","hostname":"HOST-A","level":"Info","module":"Startup","scan_id":"scan-a"},"message":"THOR started","fields":{}}`,
	`{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:36Z","hostname":"HOST-A","level":"Info","module":"Files","scan_id":"scan-a"},"message":"File assessment","score":0,"subject":{"type":"file","path":"C:\\Temp\\timed.exe","file_times":{"modified":"2026-07-21T09:00:00Z","created":"2026-07-20T08:00:00Z"}},"reasons":[]}`,
	`{"log_version":"v3.0.0","type":"THOR assessment","meta":{"time":"2026-08-22T10:41:37Z","hostname":"HOST-A","level":"Notice","module":"Eventlog","scan_id":"scan-a"},"message":"Noteworthy process start found","score":50,"subject":{"type":"process start","process":"C:\\Temp\\timed.exe","start_times":["2026-07-31T23:59:00Z","2026-08-01T00:01:00Z","2026-08-02T12:00:00Z"]},"reasons":[]}`,
	`{"log_version":"v3.0.0","type":"THOR assessment","meta":`,
}

func copySingleRowGroupCase(t *testing.T) (string, LiveConfig) {
	t.Helper()
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(filepath.Join("testdata", "live-single-row-group"))); err != nil {
		t.Fatal(err)
	}
	return root, LiveConfig{
		CaseName: fixtureCase, CaseDir: filepath.Join(root, fixtureCase),
		SessionID: fixtureSession, LogTimezone: "UTC",
	}
}

// liveQueryableEventIDs returns the sorted event IDs that a query of the
// case returns.
func liveQueryableEventIDs(t *testing.T, caseDir string) []string {
	t.Helper()
	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	result, err := engine.GetEvents(storage.EventsFilter{Limit: 100, IncludeUntimed: true})
	if err != nil || result.HasMore {
		t.Fatalf("query live case: more = %v, error = %v", result != nil && result.HasMore, err)
	}
	ids := make([]string, 0, len(result.Events))
	for _, event := range result.Events {
		ids = append(ids, event.EventID)
	}
	sort.Strings(ids)
	return ids
}

// A live case that the live importer wrote before it split segments into
// row groups recovers as written, also from its batches alone, and the
// current importer continues it with a batch of its own that a reopen
// recovers too.
func TestLiveCaseWrittenBeforeRowGroupsRecoversAndContinues(t *testing.T) {
	for _, stateLost := range []bool{false, true} {
		name := "state kept"
		if stateLost {
			name = "state lost"
		}
		t.Run(name, func(t *testing.T) {
			root, config := copySingleRowGroupCase(t)
			batches, err := storage.ListLiveBatches(filepath.Join(config.CaseDir, "events"))
			if err != nil || len(batches) != 2 {
				t.Fatalf("ListLiveBatches() = %d batches, error = %v", len(batches), err)
			}
			segments := 0
			for _, batch := range batches {
				segments += len(batch.Segments)
			}
			if segments != 5 {
				t.Fatalf("the batches hold %d segments, want 5 (2 months, then 3)", segments)
			}
			statePath := filepath.Join(config.CaseDir, ".live", liveStateFileName)
			writtenState := readLiveFile(t, statePath)
			writtenMeta := metaWithoutToolVersion(t, config.CaseDir)
			writtenIDs := liveQueryableEventIDs(t, config.CaseDir)
			if len(writtenIDs) != 7 {
				t.Fatalf("the written case holds %d events, want 7", len(writtenIDs))
			}
			if stateLost {
				if err := os.Remove(statePath); err != nil {
					t.Fatal(err)
				}
			}

			live, err := OpenLive(config)
			if err != nil {
				t.Fatalf("OpenLive() error = %v", err)
			}
			snapshot := live.Snapshot()
			if snapshot.Revision != 2 || snapshot.Lifecycle != "open" || !snapshot.Materialized ||
				snapshot.Result.InputLines != 4 || snapshot.Result.TimelineRows != 7 || snapshot.Result.Diagnostics != 1 {
				t.Fatalf("recovered snapshot = %#v", snapshot)
			}
			if got := readLiveFile(t, statePath); !stateLost && string(got) != string(writtenState) {
				t.Fatalf("recovered state.json:\n got: %s\nwant: %s", got, writtenState)
			}
			if got := metaWithoutToolVersion(t, config.CaseDir); !reflect.DeepEqual(got, writtenMeta) {
				t.Fatalf("recovered meta.json:\n got: %v\nwant: %v", got, writtenMeta)
			}
			if got := liveQueryableEventIDs(t, config.CaseDir); !reflect.DeepEqual(got, writtenIDs) {
				t.Fatalf("recovered events = %v, want %v", got, writtenIDs)
			}

			spool := filepath.Join(root, fixtureSpool)
			appendLiveLines(t, spool, fixtureRecords[1])
			continued := liveTestCheckpoint(t, fixtureSession, spool, int64(len(fixtureRecords)+1), false, "open")
			if snapshot, err := live.Apply(context.Background(), continued); err != nil || snapshot.Revision != 3 ||
				snapshot.Result.InputLines != 5 || snapshot.Result.TimelineRows != 9 {
				t.Fatalf("Apply(continued) snapshot = %#v, error = %v", snapshot, err)
			}
			reopened, err := OpenLive(config)
			if err != nil {
				t.Fatalf("OpenLive(continued case) error = %v", err)
			}
			if snapshot := reopened.Snapshot(); snapshot.Revision != 3 || snapshot.Result.TimelineRows != 9 {
				t.Fatalf("recovered continued snapshot = %#v", snapshot)
			}
			ids := liveQueryableEventIDs(t, config.CaseDir)
			if len(ids) != 9 {
				t.Fatalf("the continued case holds %d events, want 9", len(ids))
			}
		})
	}
}

// A hidden file that Finder or Explorer leaves next to the batch
// directories does not stop the case from opening.
func TestLiveCaseOpensWithAHiddenFileAmongItsBatches(t *testing.T) {
	_, config := copySingleRowGroupCase(t)
	if err := os.WriteFile(filepath.Join(config.CaseDir, "events", "batches", ".DS_Store"), []byte("finder"), 0o600); err != nil {
		t.Fatal(err)
	}
	live, err := OpenLive(config)
	if err != nil {
		t.Fatalf("OpenLive() error = %v", err)
	}
	if snapshot := live.Snapshot(); snapshot.Revision != 2 || snapshot.Result.TimelineRows != 7 {
		t.Fatalf("recovered snapshot = %#v", snapshot)
	}
}
