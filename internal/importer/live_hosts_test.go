package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// manyHostsBatchIDs are the batches that this release commits for the
// fixture of TestLiveProjectionOfManyHostsMatchesWholeFileImport. A batch ID
// is a digest of the batch metadata: its source ranges, counters and host
// names. Recovery verifies every committed batch against its ID, so a change
// of any of them would make existing live cases unreadable.
var manyHostsBatchIDs = []string{
	"r000000000001-627e5543ba841fac470964c8", "r000000000002-940328731f400a300c238fab",
	"r000000000003-92bcf188f3cfc5025166f9e1", "r000000000004-f028d3b27f902a5c264eb5eb",
	"r000000000005-8c55772d4eb7b9e80c679110", "r000000000006-baab89bde818be3d6d625ac3",
	"r000000000007-62ead4f955c4d2d8fed4cba5", "r000000000008-d9e594e1e074b12dbef51778",
	"r000000000009-8170dcca74cfc3c3319e9a27", "r000000000010-d186a90f6d5a74b92d06e18b",
}

// manyHostsInlineBatchIDs are the batches that earlier releases committed for
// the same fixture, with the receiver's ingestion metadata inline (batch
// metadata version 1).
var manyHostsInlineBatchIDs = []string{
	"r000000000001-1a90209b897a42c1bdad66de", "r000000000002-0f7b353dc0688ff0d8c72d80",
	"r000000000003-c9bcfd1defe386317a1e3741", "r000000000004-c112d52fe7d5d68586572b3b",
	"r000000000005-152e82b24b9598e6f7c3210a", "r000000000006-17d4ab3da835f404045fbad9",
	"r000000000007-db60d0eb3eb79b297f39bc10", "r000000000008-e3205902d9cead531380f34b",
	"r000000000009-f24707869eb5ec4114e4ce99", "r000000000010-71f2bb3b99a718e3097f0280",
}

// TestLiveProjectionOfManyHostsMatchesWholeFileImport projects a THOR log
// whose records come from 300 hosts, and a legacy audit trail, through many
// live batches. The batches keep their IDs and, with the ingestion metadata
// put back inline, the IDs earlier releases gave them. The case holds exactly
// the rows, event IDs, counters, host names and diagnostics that a whole-file
// import of the same inputs holds.
func TestLiveProjectionOfManyHostsMatchesWholeFileImport(t *testing.T) {
	root := t.TempDir()
	fixture := writeManyHostsFixture(t, root, 300)
	const caseName = "many-hosts"
	wholeDir := filepath.Join(root, "whole", caseName)
	whole, err := Run(Config{
		LogPaths: fixture.paths, CaseName: caseName, CaseDir: wholeDir,
		EventsDir: filepath.Join(wholeDir, "events"), Workers: 1, LogTimezone: "UTC",
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	liveDir := filepath.Join(root, "live", caseName)
	liveResult := projectManyHostsFixture(t, liveDir, fixture, 0)
	if revision := len(manyHostsCommittedBatchIDs(t, liveDir)); revision < 8 {
		t.Fatalf("live projection took %d batches, want many so that deltas are accumulated", revision)
	}
	if got := manyHostsCommittedBatchIDs(t, liveDir); !reflect.DeepEqual(got, manyHostsBatchIDs) {
		t.Errorf("committed live batch IDs changed:\n got: %#v\nwant: %#v", got, manyHostsBatchIDs)
	}
	batches, err := storage.ListLiveBatches(filepath.Join(liveDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	inlineIDs := make([]string, 0, len(batches))
	for _, batch := range batches {
		var metadata liveBatchMetadata
		if err := json.Unmarshal(batch.Metadata, &metadata); err != nil {
			t.Fatal(err)
		}
		ingestion, err := loadLiveBatchIngestion(liveDir, metadata)
		if err != nil || ingestion == nil {
			t.Fatalf("ingestion metadata of batch %s = %v, error = %v", batch.ID, ingestion, err)
		}
		metadata.Version, metadata.Ingestion, metadata.IngestionSHA256 = liveBatchInlineIngestionVersion, ingestion, ""
		id, err := liveBatchID(metadata)
		if err != nil {
			t.Fatal(err)
		}
		inlineIDs = append(inlineIDs, id)
	}
	if !reflect.DeepEqual(inlineIDs, manyHostsInlineBatchIDs) {
		t.Errorf("batch IDs with inline ingestion metadata changed:\n got: %#v\nwant: %#v", inlineIDs, manyHostsInlineBatchIDs)
	}

	wholeJSON := resultWithoutFiles(t, whole)
	liveJSON := resultWithoutFiles(t, liveResult)
	for key, want := range wholeJSON {
		if got := compactJSON(t, liveJSON[key]); got != compactJSON(t, want) {
			t.Errorf("live Result.%s = %s, whole-file import = %s", key, got, compactJSON(t, want))
		}
	}
	wholeMeta := readMetaKeys(t, wholeDir)
	liveMeta := readMetaKeys(t, liveDir)
	for _, key := range []string{
		"input_lines", "timeline_rows", "untimed_rows", "source_records", "import_diagnostics",
		"object_type_counts", "source_object_type_counts", "time_basis_counts", "record_kind_counts",
		"min_ts", "max_ts", "hostnames", "source_files",
	} {
		if liveMeta[key] != wholeMeta[key] {
			t.Errorf("live meta.json %s = %s, whole-file import = %s", key, liveMeta[key], wholeMeta[key])
		}
	}
	var hostnames []string
	if err := json.Unmarshal([]byte(liveMeta["hostnames"]), &hostnames); err != nil || len(hostnames) != 300 {
		t.Fatalf("live meta.json hostnames = %d, error = %v; want 300", len(hostnames), err)
	}

	wholeRows, liveRows := manyHostsRows(t, wholeDir), manyHostsRows(t, liveDir)
	if int64(len(liveRows)) != whole.TimelineRows {
		t.Fatalf("live case has %d rows, want %d", len(liveRows), whole.TimelineRows)
	}
	if !reflect.DeepEqual(liveRows, wholeRows) {
		for index := range liveRows {
			if index >= len(wholeRows) || liveRows[index] != wholeRows[index] {
				t.Fatalf("live row %d differs from the whole-file import:\n live: %s\nwhole: %s", index, liveRows[index], wholeRows[min(index, len(wholeRows)-1)])
			}
		}
		t.Fatalf("live case has %d rows, whole-file import %d", len(liveRows), len(wholeRows))
	}
	wholeDiagnostics, wholeErr := sortedLines(filepath.Join(wholeDir, importDiagnosticReportName))
	liveDiagnostics, liveErr := sortedLines(filepath.Join(liveDir, importDiagnosticReportName))
	if wholeErr != nil || liveErr != nil {
		t.Fatalf("read diagnostics: whole-file import %v, live %v", wholeErr, liveErr)
	}
	if len(liveDiagnostics) == 0 || !reflect.DeepEqual(liveDiagnostics, wholeDiagnostics) {
		t.Fatalf("live diagnostics differ from the whole-file import:\n live: %q\nwhole: %q", liveDiagnostics, wholeDiagnostics)
	}
}

// Normalizing a batch must not cost more per line when its records come from
// more hosts: a batch from as many hosts as it has lines allocates about what
// the same batch from one host does.
func TestLiveBatchCostDoesNotGrowWithItsHosts(t *testing.T) {
	const lines = 4000
	allocated := func(hosts int) uint64 {
		root := t.TempDir()
		spool := filepath.Join(root, "host.jsonl")
		records := make([]string, lines)
		for index := range records {
			records[index] = strings.Replace(liveMessage, `"hostname":"HOST1"`, fmt.Sprintf(`"hostname":"HOST-%05d"`, index%hosts), 1)
		}
		writeLiveLines(t, spool, records...)
		live, err := OpenLive(LiveConfig{
			CaseName: "hosts", CaseDir: filepath.Join(root, "hosts"), SessionID: "session-hosts",
			LogTimezone: "UTC", MaxBatchBytes: 1 << 30,
		})
		if err != nil {
			t.Fatal(err)
		}
		live.mu.Lock()
		defer live.mu.Unlock()
		planned, _, err := live.planRanges(liveTestCheckpoint(t, "session-hosts", spool, lines, false, "open"))
		if err != nil {
			t.Fatal(err)
		}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, delta, _, _, err := live.normalizeRanges(context.Background(), planned)
		runtime.ReadMemStats(&after)
		if err != nil || len(delta.Hostnames) != hosts || delta.Result.InputLines != lines {
			t.Fatalf("normalizeRanges() = %d hosts, %d lines, error %v; want %d hosts, %d lines",
				len(delta.Hostnames), delta.Result.InputLines, err, hosts, lines)
		}
		return after.TotalAlloc - before.TotalAlloc
	}
	one, many := allocated(1), allocated(lines)
	if many > 2*one {
		t.Fatalf("normalizing %d lines from %d hosts allocated %d bytes, from one host %d; want at most twice as much",
			lines, lines, many, one)
	}
}

// The parse workers of a batch take its records in no fixed order. The
// batches, their Parquet segments and the diagnostics report must not depend
// on it: one worker and eight commit byte-identical batches. (A column chunk
// lists its encodings in map order only once it falls back from a 1 MiB
// dictionary; batches of 16 KiB never do, so their files are byte-stable.)
func TestLiveBatchesDoNotDependOnTheParseWorkers(t *testing.T) {
	root := t.TempDir()
	fixture := writeManyHostsFixture(t, root, 300)
	var want []storage.LiveBatch
	var wantReport []byte
	for _, workers := range []int{1, 2, 8} {
		caseDir := filepath.Join(root, fmt.Sprintf("workers-%d", workers), "many-hosts")
		projectManyHostsFixture(t, caseDir, fixture, workers)
		batches, err := storage.ListLiveBatches(filepath.Join(caseDir, "events"))
		if err != nil {
			t.Fatal(err)
		}
		report, err := os.ReadFile(filepath.Join(caseDir, importDiagnosticReportName))
		if err != nil {
			t.Fatal(err)
		}
		if want == nil {
			want, wantReport = batches, report
			if got := manyHostsCommittedBatchIDs(t, caseDir); !reflect.DeepEqual(got, manyHostsBatchIDs) {
				t.Fatalf("one worker committed batches %#v, want %#v", got, manyHostsBatchIDs)
			}
			continue
		}
		if !reflect.DeepEqual(batches, want) {
			t.Errorf("%d workers committed other batches than one worker:\n got: %+v\nwant: %+v", workers, batches, want)
		}
		if string(report) != string(wantReport) {
			t.Errorf("%d workers wrote another diagnostics report than one worker", workers)
		}
	}
}

// An Apply cancelled while its workers parse the batch publishes nothing; the
// next Apply projects the same range.
func TestLiveApplyCancelledWhileItsWorkersParsePublishesNothing(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "cancelled")
	spool := filepath.Join(root, "host.jsonl")
	const records = 50
	writeLiveSpool(t, spool, slices.Repeat([]int{300}, records)...)
	const sessionID = "session-cancelled"
	live, err := OpenLive(LiveConfig{CaseName: "cancelled", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC", Workers: 4})
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, spool, records))
	// Reading the batch checks the context once a record; the parse workers
	// then find it cancelled.
	cancelled := &cancelAfterChecks{Context: context.Background(), checks: records}
	if _, err := live.Apply(cancelled, checkpoint); !errors.Is(err, context.Canceled) {
		t.Fatalf("Apply(cancelled while parsing) error = %v, want %v", err, context.Canceled)
	}
	if snapshot := live.Snapshot(); snapshot.Revision != 0 || snapshot.Materialized {
		t.Fatalf("snapshot after a cancelled Apply = %#v, want nothing projected", snapshot)
	}
	if _, err := os.Lstat(caseDir); !os.IsNotExist(err) {
		t.Fatalf("a cancelled first Apply created the case: %v", err)
	}
	if snapshot, err := live.Apply(context.Background(), checkpoint); err != nil || snapshot.Revision != 1 || snapshot.ProjectedRecords != records {
		t.Fatalf("Apply(after cancellation) snapshot = %#v, error = %v", snapshot, err)
	}
}

// cancelAfterChecks is a context that its first checks calls of Err find
// live and every later one cancelled.
type cancelAfterChecks struct {
	context.Context
	checks int64
	calls  atomic.Int64
}

func (c *cancelAfterChecks) Err() error {
	if c.calls.Add(1) > c.checks {
		return context.Canceled
	}
	return nil
}

func TestOpenLiveBoundsTheParseWorkers(t *testing.T) {
	for _, test := range []struct {
		workers, want int
		wantErr       bool
	}{
		{workers: 0, want: 4}, {workers: 1, want: 1}, {workers: MaxWorkers, want: MaxWorkers},
		{workers: -1, wantErr: true}, {workers: MaxWorkers + 1, wantErr: true},
	} {
		live, err := OpenLive(LiveConfig{
			CaseName: "workers", CaseDir: filepath.Join(t.TempDir(), "workers"), SessionID: "session-workers",
			LogTimezone: "UTC", Workers: test.workers,
		})
		if test.wantErr {
			if err == nil || !strings.Contains(err.Error(), "live workers must be between 1 and 64") {
				t.Errorf("OpenLive(Workers: %d) error = %v, want the worker bounds", test.workers, err)
			}
			continue
		}
		if err != nil || live.cfg.Workers != test.want {
			t.Errorf("OpenLive(Workers: %d) = %d workers, error %v; want %d", test.workers, live.cfg.Workers, err, test.want)
		}
	}
}

// writeManyHostsFixture writes the lines of the accounting fixture 40 and 10
// times, the records of its THOR log spread over hosts hosts in turn, so that
// every counter, diagnostic and fallback line occurs in many batches.
func writeManyHostsFixture(t *testing.T, dir string, hosts int) accountingFixture {
	t.Helper()
	var thorLines []string
	hosted := 0
	for range 40 {
		for _, line := range accountingThorLogLines() {
			if strings.Contains(line, `"hostname":"HOST1"`) {
				line = strings.ReplaceAll(line, `"hostname":"HOST1"`, fmt.Sprintf(`"hostname":"HOST-%03d"`, hosted%hosts))
				hosted++
			}
			thorLines = append(thorLines, line)
		}
	}
	var auditLines []string
	for range 10 {
		auditLines = append(auditLines, accountingAuditTrailLines()...)
	}
	fixture := accountingFixture{}
	for _, input := range []struct {
		name  string
		lines []string
	}{{"one.jsonl", thorLines}, {"two.jsonl", auditLines}} {
		path := filepath.Join(dir, input.name)
		content := strings.Join(input.lines, "\n") + "\n"
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		fixture.paths = append(fixture.paths, path)
		fixture.sizes = append(fixture.sizes, int64(len(content)))
	}
	return fixture
}

// projectManyHostsFixture finalizes a live case of the fixture in batches of
// at most 16 KiB, parsed by workers parse workers (0 for the default). The
// import time and the checkpoint are fixed, so that the batch IDs depend on
// nothing else than the projection.
func projectManyHostsFixture(t *testing.T, caseDir string, fixture accountingFixture, workers int) *Result {
	t.Helper()
	const sessionID = "session-many-hosts"
	live, err := OpenLive(LiveConfig{
		CaseName: filepath.Base(caseDir), CaseDir: caseDir, SessionID: sessionID,
		LogTimezone: "UTC", MaxBatchBytes: 16 << 10, Workers: workers,
	})
	if err != nil {
		t.Fatalf("OpenLive() error = %v", err)
	}
	live.state.ImportTime = time.Date(2026, time.October, 1, 12, 0, 0, 0, time.UTC)
	received := time.Date(2026, time.October, 1, 12, 30, 0, 0, time.UTC)
	records := int64(len(accountingThorLogLines())*40 + len(accountingAuditTrailLines())*10)
	checkpoint := LiveCheckpoint{
		SessionID: sessionID,
		Sources: []LiveSource{
			{Name: "one.jsonl", Path: fixture.paths[0], CommittedBytes: fixture.sizes[0], CommittedRecords: 600},
			{Name: "two.jsonl", Path: fixture.paths[1], CommittedBytes: fixture.sizes[1], CommittedRecords: 120, Fallback: true},
		},
		Ingestion: &timeline.IngestionMeta{
			NetworkReceived: true, SessionID: sessionID, Lifecycle: "finalizing",
			Records: records, Bytes: fixture.sizes[0] + fixture.sizes[1], LastReceivedAt: &received,
			Finalization: timeline.IngestionFinalizationMeta{Status: "finalizing"},
		},
	}
	result, err := live.Finalize(context.Background(), checkpoint)
	if err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	return result
}

// manyHostsCommittedBatchIDs returns the IDs of the committed batches of a
// live case in revision order.
func manyHostsCommittedBatchIDs(t *testing.T, caseDir string) []string {
	t.Helper()
	batches, err := storage.ListLiveBatches(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(batches))
	for _, batch := range batches {
		ids = append(ids, batch.ID)
	}
	return ids
}

// manyHostsRows returns every row of a case as JSON, sorted, without the scan
// columns, which only the whole-file import derives.
func manyHostsRows(t *testing.T, caseDir string) []string {
	t.Helper()
	engine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	result, err := engine.GetEvents(storage.EventsFilter{Limit: 100000, IncludeUntimed: true})
	if err != nil || result.HasMore {
		t.Fatalf("query %s: more = %v, error = %v", caseDir, result != nil && result.HasMore, err)
	}
	rows := make([]string, 0, len(result.Events))
	for _, event := range result.Events {
		event.ScanState, event.ScanCompletionEvidence, event.ScanCoverage = "", "", ""
		event.ScanPopulationEligible, event.ScanFirstReceivedAt, event.ScanLastReceivedAt = nil, nil, nil
		data, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, string(data))
	}
	sort.Strings(rows)
	return rows
}
