package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// Apply projects at most MaxBatchBytes of committed spool per batch and cuts
// a batch only after a complete record. Five records of 400 bytes and a
// budget of 1024 bytes give batches of two, two and one record. A source's
// receiver record count advances only with the batch that catches it up.
func TestLiveApplySplitsASpoolAtRecordBoundariesWithinTheBatchBudget(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "split")
	spool := filepath.Join(root, "host.jsonl")
	writeLiveSpool(t, spool, 400, 400, 400, 400, 400)
	const sessionID = "session-split"
	live, err := OpenLive(LiveConfig{
		CaseName: "split", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC", MaxBatchBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, spool, 5))

	wantCursors := []LiveSourceCursor{
		{Name: "host.jsonl", Bytes: 800, Lines: 2},
		{Name: "host.jsonl", Bytes: 1600, Lines: 4},
		{Name: "host.jsonl", Bytes: 2000, Lines: 5, ReceiverRecords: 5},
	}
	for index, want := range wantCursors {
		snapshot, err := live.Apply(context.Background(), checkpoint)
		if err != nil {
			t.Fatalf("Apply(%d) error = %v", index+1, err)
		}
		caughtUp := index == len(wantCursors)-1
		if snapshot.Revision != int64(index+1) || snapshot.CaughtUp != caughtUp || snapshot.ProjectedBytes != want.Bytes ||
			snapshot.Result.InputLines != want.Lines || len(snapshot.Sources) != 1 || snapshot.Sources[0] != want {
			t.Fatalf("Apply(%d) snapshot = %#v, want revision %d, caught up %v, cursor %#v",
				index+1, snapshot, index+1, caughtUp, want)
		}
	}
	if snapshot, err := live.Apply(context.Background(), checkpoint); err != nil || snapshot.Revision != 3 || !snapshot.CaughtUp {
		t.Fatalf("Apply(caught up) snapshot = %#v, error = %v; want revision 3, nothing new", snapshot, err)
	}

	wantRanges := [][]liveSourceRange{
		{{Name: "host.jsonl", StartByte: 0, EndByte: 800, StartLine: 0, EndLine: 2}},
		{{Name: "host.jsonl", StartByte: 800, EndByte: 1600, StartLine: 2, EndLine: 4}},
		{{Name: "host.jsonl", StartByte: 1600, EndByte: 2000, StartLine: 4, EndLine: 5, ReceiverRecordsAfter: 5, CaughtUp: true}},
	}
	if got := liveBatchRanges(t, caseDir); !reflect.DeepEqual(got, wantRanges) {
		t.Fatalf("batch ranges:\n got: %#v\nwant: %#v", got, wantRanges)
	}
	if got, want := liveRecordNames(liveQueryableRecords(t, caseDir)), []string{
		"host.jsonl:1", "host.jsonl:2", "host.jsonl:3", "host.jsonl:4", "host.jsonl:5",
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("queryable records = %v, want every record once: %v", got, want)
	}
}

// Finalize keeps applying bounded batches until the projection has caught up
// with the final checkpoint, and seals the case only then.
func TestLiveFinalizeProjectsEveryRemainingBatchBeforeSealing(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "split-final")
	spool := filepath.Join(root, "host.jsonl")
	writeLiveSpool(t, spool, 400, 400, 400, 400, 400)
	const sessionID = "session-split-final"
	live, err := OpenLive(LiveConfig{
		CaseName: "split-final", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC", MaxBatchBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := live.Finalize(context.Background(), liveRebuildCheckpoint(t, sessionID, "finalizing", liveRebuildSource(t, spool, 5)))
	if err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	if result.InputLines != 5 || result.InputBytes != 2000 {
		t.Fatalf("Finalize() result = %#v, want 5 lines and 2000 bytes", result)
	}
	if snapshot := live.Snapshot(); snapshot.Revision != 3 || snapshot.Lifecycle != "published" || !snapshot.CaughtUp {
		t.Fatalf("snapshot after Finalize = %#v, want three batches, published", snapshot)
	}
	if ranges := liveBatchRanges(t, caseDir); len(ranges) != 3 {
		t.Fatalf("Finalize committed %d batches, want 3: %#v", len(ranges), ranges)
	}
}

// One budget covers every source of a batch. Sources are planned in name
// order whatever order the checkpoint lists them in; a source that does not
// fit is cut at a record boundary, or it and every source after it is left
// for the next batch.
func TestLiveApplySharesOneBatchBudgetAcrossSources(t *testing.T) {
	tests := []struct {
		name   string
		spools map[string][]int // record sizes, line feed included
		want   [][]liveSourceRange
	}{
		{
			name:   "first source fills the budget exactly",
			spools: map[string][]int{"a.jsonl": {512, 512}, "b.jsonl": {400}},
			want: [][]liveSourceRange{
				{{Name: "a.jsonl", EndByte: 1024, EndLine: 2, ReceiverRecordsAfter: 2, CaughtUp: true}},
				{{Name: "b.jsonl", EndByte: 400, EndLine: 1, ReceiverRecordsAfter: 1, CaughtUp: true}},
			},
		},
		{
			name:   "next source does not fit and holds back the sources after it",
			spools: map[string][]int{"a.jsonl": {600}, "b.jsonl": {600}, "c.jsonl": {300}},
			want: [][]liveSourceRange{
				{{Name: "a.jsonl", EndByte: 600, EndLine: 1, ReceiverRecordsAfter: 1, CaughtUp: true}},
				{
					{Name: "b.jsonl", EndByte: 600, EndLine: 1, ReceiverRecordsAfter: 1, CaughtUp: true},
					{Name: "c.jsonl", EndByte: 300, EndLine: 1, ReceiverRecordsAfter: 1, CaughtUp: true},
				},
			},
		},
		{
			name:   "leftover budget takes whole records of the next source",
			spools: map[string][]int{"a.jsonl": {400}, "b.jsonl": {300, 300, 300}},
			want: [][]liveSourceRange{
				{
					{Name: "a.jsonl", EndByte: 400, EndLine: 1, ReceiverRecordsAfter: 1, CaughtUp: true},
					{Name: "b.jsonl", EndByte: 600, EndLine: 2},
				},
				{{Name: "b.jsonl", StartByte: 600, EndByte: 900, StartLine: 2, EndLine: 3, ReceiverRecordsAfter: 3, CaughtUp: true}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			caseDir := filepath.Join(root, "shared-budget")
			const sessionID = "session-shared-budget"
			names := make([]string, 0, len(tt.spools))
			for name := range tt.spools {
				names = append(names, name)
			}
			sort.Sort(sort.Reverse(sort.StringSlice(names)))
			sources := make([]LiveSource, 0, len(names))
			for _, name := range names {
				path := filepath.Join(root, name)
				writeLiveSpool(t, path, tt.spools[name]...)
				sources = append(sources, liveRebuildSource(t, path, int64(len(tt.spools[name]))))
			}
			live, err := OpenLive(LiveConfig{
				CaseName: "shared-budget", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC", MaxBatchBytes: 1024,
			})
			if err != nil {
				t.Fatal(err)
			}
			checkpoint := liveRebuildCheckpoint(t, sessionID, "open", sources...)
			for index := range tt.want {
				snapshot, err := live.Apply(context.Background(), checkpoint)
				if caughtUp := index == len(tt.want)-1; err != nil || snapshot.CaughtUp != caughtUp {
					t.Fatalf("Apply(%d) caught up = %v, error = %v; want caught up %v", index+1, snapshot.CaughtUp, err, caughtUp)
				}
			}
			if got := liveBatchRanges(t, caseDir); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("batch ranges:\n got: %#v\nwant: %#v", got, tt.want)
			}
		})
	}
}

// A record larger than the batch budget, but within the record limit, is
// published in a batch of its own instead of stalling the projection. The
// second case's record is longer than the 64 KiB buffer that finds its end.
func TestLiveApplyPublishesARecordLargerThanTheBatchBudgetAlone(t *testing.T) {
	tests := []struct {
		name           string
		record         int
		maxRecordBytes int
	}{
		{name: "record over the batch budget", record: 2000, maxRecordBytes: 4096},
		{name: "record over the read buffer", record: 100 << 10, maxRecordBytes: 128 << 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			caseDir := filepath.Join(root, "large-record")
			spool := filepath.Join(root, "host.jsonl")
			writeLiveSpool(t, spool, 300, tt.record, 300)
			const sessionID = "session-large-record"
			live, err := OpenLive(LiveConfig{
				CaseName: "large-record", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC",
				MaxBatchBytes: 1024, MaxRecordBytes: tt.maxRecordBytes,
			})
			if err != nil {
				t.Fatal(err)
			}
			checkpoint := liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, spool, 3))
			var snapshot LiveSnapshot
			for apply := 1; apply <= 3; apply++ {
				if snapshot, err = live.Apply(context.Background(), checkpoint); err != nil || snapshot.CaughtUp != (apply == 3) {
					t.Fatalf("Apply(%d) caught up = %v, error = %v", apply, snapshot.CaughtUp, err)
				}
			}
			end := int64(300 + tt.record)
			want := [][]liveSourceRange{
				{{Name: "host.jsonl", StartByte: 0, EndByte: 300, StartLine: 0, EndLine: 1}},
				{{Name: "host.jsonl", StartByte: 300, EndByte: end, StartLine: 1, EndLine: 2}},
				{{Name: "host.jsonl", StartByte: end, EndByte: end + 300, StartLine: 2, EndLine: 3, ReceiverRecordsAfter: 3, CaughtUp: true}},
			}
			if got := liveBatchRanges(t, caseDir); !reflect.DeepEqual(got, want) {
				t.Fatalf("batch ranges:\n got: %#v\nwant: %#v", got, want)
			}
			if snapshot.Result.NormalizedLines != 3 || snapshot.Result.FallbackLines != 0 {
				t.Fatalf("result = %#v, want three normalized records", snapshot.Result)
			}
		})
	}
}

// A record over the record limit, or a committed prefix that ends inside a
// record, stops the projection at the last complete batch before it. Records
// before it are published only when the batch budget had already cut them
// into a batch of their own. The error does not put the case into the failed
// state: the same checkpoint fails the same way again.
func TestLiveApplyStopsAtARecordItCannotBound(t *testing.T) {
	record := func(size int) string { return liveRecordOfSize(t, size) + "\n" }
	unterminated := func(size int) string { return liveRecordOfSize(t, size) }
	tests := []struct {
		name           string
		content        string
		maxBatchBytes  int64
		maxRecordBytes int
		wantProjected  int64
		wantErr        string
	}{
		{
			name:    "record over the record limit and the batch budget",
			content: record(300) + record(2000), maxBatchBytes: 1024, maxRecordBytes: 1024,
			wantProjected: 300, wantErr: "live source record exceeds configured limit",
		},
		{
			name:    "record over the record limit within the batch budget",
			content: record(300) + record(2000), maxBatchBytes: 1 << 20, maxRecordBytes: 1024,
			wantProjected: 0, wantErr: "committed live source record exceeds configured limit",
		},
		{
			name:    "prefix ends inside a record over the batch budget",
			content: record(300) + unterminated(2000), maxBatchBytes: 1024, maxRecordBytes: 4096,
			wantProjected: 300, wantErr: "committed live source prefix does not end at a record boundary",
		},
		{
			name:    "prefix ends inside a record within the batch budget",
			content: record(300) + unterminated(500), maxBatchBytes: 1024, maxRecordBytes: 4096,
			wantProjected: 0, wantErr: "committed live source prefix contains an incomplete record",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			caseDir := filepath.Join(root, "unbounded")
			spool := filepath.Join(root, "host.jsonl")
			if err := os.WriteFile(spool, []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			const sessionID = "session-unbounded"
			live, err := OpenLive(LiveConfig{
				CaseName: "unbounded", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC",
				MaxBatchBytes: tt.maxBatchBytes, MaxRecordBytes: tt.maxRecordBytes,
			})
			if err != nil {
				t.Fatal(err)
			}
			checkpoint := liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, spool, 2))
			for apply := 1; err == nil; apply++ {
				if apply > 3 {
					t.Fatal("Apply() kept succeeding, want an error")
				}
				_, err = live.Apply(context.Background(), checkpoint)
			}
			if !strings.Contains(err.Error(), tt.wantErr) || errors.Is(err, ErrLiveProjectionFail) {
				t.Fatalf("Apply() error = %v, want %q", err, tt.wantErr)
			}
			if snapshot := live.Snapshot(); snapshot.ProjectedBytes != tt.wantProjected {
				t.Fatalf("projected bytes = %d, want %d", snapshot.ProjectedBytes, tt.wantProjected)
			}
			if _, statErr := os.Lstat(caseDir); tt.wantProjected == 0 && !os.IsNotExist(statErr) {
				t.Fatalf("case directory was published without a batch: %v", statErr)
			}
			if _, retryErr := live.Apply(context.Background(), checkpoint); retryErr == nil || retryErr.Error() != err.Error() {
				t.Fatalf("Apply(retry) error = %v, want %v again", retryErr, err)
			}
		})
	}
}

// An Apply cancelled while it parses its batch publishes nothing; the next
// Apply projects the same range.
func TestLiveApplyCancelledWhileParsingPublishesNothing(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "cancelled")
	spool := filepath.Join(root, "host.jsonl")
	writeLiveSpool(t, spool, 300)
	const sessionID = "session-cancelled"
	live, err := OpenLive(LiveConfig{CaseName: "cancelled", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := live.Apply(context.Background(), liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, spool, 1))); err != nil {
		t.Fatal(err)
	}
	appendLiveLines(t, spool, liveRecordOfSize(t, 300))
	checkpoint := liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, spool, 2))
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := live.Apply(cancelled, checkpoint); !errors.Is(err, context.Canceled) {
		t.Fatalf("Apply(cancelled) error = %v, want %v", err, context.Canceled)
	}
	if snapshot := live.Snapshot(); snapshot.Revision != 1 || snapshot.ProjectedBytes != 300 {
		t.Fatalf("snapshot after a cancelled Apply = %#v, want revision 1 with 300 bytes", snapshot)
	}
	if snapshot, err := live.Apply(context.Background(), checkpoint); err != nil || snapshot.Revision != 2 || snapshot.ProjectedBytes != 600 {
		t.Fatalf("Apply(after cancellation) snapshot = %#v, error = %v", snapshot, err)
	}
	want := [][]liveSourceRange{
		{{Name: "host.jsonl", EndByte: 300, EndLine: 1, ReceiverRecordsAfter: 1, CaughtUp: true}},
		{{Name: "host.jsonl", StartByte: 300, EndByte: 600, StartLine: 1, EndLine: 2, ReceiverRecordsAfter: 2, CaughtUp: true}},
	}
	if got := liveBatchRanges(t, caseDir); !reflect.DeepEqual(got, want) {
		t.Fatalf("batch ranges:\n got: %#v\nwant: %#v", got, want)
	}
}

// Apply refuses a checkpoint that does not extend what is already projected.
// A refusal changes nothing, and the case keeps accepting valid checkpoints.
func TestLiveApplyRejectsCheckpointsThatDoNotExtendTheProjection(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "checked")
	spool := filepath.Join(root, "host.jsonl")
	writeLiveSpool(t, spool, 300, 300)
	link := filepath.Join(root, "link.jsonl")
	if err := os.Symlink(spool, link); err != nil {
		t.Fatal(err)
	}
	const sessionID = "session-checked"
	live, err := OpenLive(LiveConfig{CaseName: "checked", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	valid := liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, spool, 2))
	before, err := live.Apply(context.Background(), valid)
	if err != nil || before.Revision != 1 || before.ProjectedBytes != 600 {
		t.Fatalf("Apply(valid) snapshot = %#v, error = %v", before, err)
	}

	tests := []struct {
		name     string
		mutate   func(*LiveCheckpoint)
		want     error
		wantText string
	}{
		{"another session", func(c *LiveCheckpoint) { c.SessionID = "other" }, ErrLiveCaseConflict, ""},
		{"ingestion of another session", func(c *LiveCheckpoint) { c.Ingestion.SessionID = "other" }, ErrLiveCaseConflict, ""},
		{"no ingestion metadata", func(c *LiveCheckpoint) { c.Ingestion = nil }, ErrLiveCaseConflict, ""},
		{"projected source missing", func(c *LiveCheckpoint) { c.Sources = nil }, ErrLiveSourceChanged, "projected source disappeared"},
		{"duplicate source", func(c *LiveCheckpoint) { c.Sources = append(c.Sources, c.Sources[0]) }, ErrLiveSourceChanged, "duplicate source name"},
		{"source moved backwards", func(c *LiveCheckpoint) { c.Sources[0].CommittedBytes = 300 }, ErrLiveSourceChanged, "moved backwards"},
		{"fewer receiver records", func(c *LiveCheckpoint) { c.Sources[0].CommittedRecords = 1 }, ErrLiveSourceChanged, "moved backwards"},
		{"source changed format", func(c *LiveCheckpoint) { c.Sources[0].Fallback = true }, ErrLiveSourceChanged, "changed format"},
		{"source name is a path", func(c *LiveCheckpoint) { c.Sources[0].Name = "spool/host.jsonl" }, ErrLiveSourceChanged, "source identity is invalid"},
		{"relative source path", func(c *LiveCheckpoint) { c.Sources[0].Path = "host.jsonl" }, ErrLiveSourceChanged, "source path is invalid"},
		{"path names another file", func(c *LiveCheckpoint) { c.Sources[0].Path = filepath.Join(root, "other.jsonl") }, ErrLiveSourceChanged, "source path is invalid"},
		{"prefix longer than the file", func(c *LiveCheckpoint) { c.Sources[0].CommittedBytes = 601 }, ErrLiveSourceChanged, "prefix is unavailable"},
		{"new source is a symlink", func(c *LiveCheckpoint) {
			c.Sources = append(c.Sources, LiveSource{Name: "link.jsonl", Path: link, CommittedBytes: 600, CommittedRecords: 2})
		}, ErrLiveSourceChanged, "prefix is unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkpoint := cloneLiveCheckpoint(valid)
			tt.mutate(&checkpoint)
			if _, err := live.Apply(context.Background(), checkpoint); !errors.Is(err, tt.want) || !strings.Contains(err.Error(), tt.wantText) {
				t.Fatalf("Apply() error = %v, want %v (%q)", err, tt.want, tt.wantText)
			}
			if after := live.Snapshot(); after.Revision != before.Revision || !reflect.DeepEqual(after.Sources, before.Sources) {
				t.Fatalf("snapshot after a refused checkpoint = %#v, want %#v", after, before)
			}
		})
	}
	appendLiveLines(t, spool, liveRecordOfSize(t, 300))
	if snapshot, err := live.Apply(context.Background(), liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, spool, 3))); err != nil ||
		snapshot.Revision != 2 || snapshot.ProjectedBytes != 900 {
		t.Fatalf("Apply(valid after refusals) snapshot = %#v, error = %v", snapshot, err)
	}
}

// OpenLive applies the default limits when none are set and refuses limits
// outside their documented ranges.
func TestOpenLiveBoundsTheBatchAndRecordLimits(t *testing.T) {
	tests := []struct {
		name           string
		maxBatchBytes  int64
		maxRecordBytes int
		wantBatch      int64
		wantRecord     int
		wantErr        string
	}{
		{name: "defaults", wantBatch: 64 << 20, wantRecord: 64 << 20},
		{name: "smallest limits", maxBatchBytes: 1024, maxRecordBytes: 1024, wantBatch: 1024, wantRecord: 1024},
		{name: "largest limits", maxBatchBytes: 1 << 30, maxRecordBytes: 64 << 20, wantBatch: 1 << 30, wantRecord: 64 << 20},
		{name: "batch limit too small", maxBatchBytes: 1023, wantErr: "live batch byte limit"},
		{name: "batch limit too large", maxBatchBytes: 1<<30 + 1, wantErr: "live batch byte limit"},
		{name: "negative batch limit", maxBatchBytes: -1, wantErr: "live batch byte limit"},
		{name: "record limit too small", maxRecordBytes: 1023, wantErr: "live record byte limit"},
		{name: "record limit too large", maxRecordBytes: 64<<20 + 1, wantErr: "live record byte limit"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			live, err := OpenLive(LiveConfig{
				CaseName: "limits", CaseDir: filepath.Join(t.TempDir(), "limits"), SessionID: "session-limits",
				LogTimezone: "UTC", MaxBatchBytes: tt.maxBatchBytes, MaxRecordBytes: tt.maxRecordBytes,
			})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("OpenLive() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("OpenLive() error = %v", err)
			}
			if live.cfg.MaxBatchBytes != tt.wantBatch || live.cfg.MaxRecordBytes != tt.wantRecord {
				t.Fatalf("limits = %d/%d, want %d/%d", live.cfg.MaxBatchBytes, live.cfg.MaxRecordBytes, tt.wantBatch, tt.wantRecord)
			}
		})
	}
}

// liveRecordOfSize returns a THOR message record that takes exactly size bytes
// in a spool once its line feed is added, so that tests can place batch
// boundaries at exact byte offsets.
func liveRecordOfSize(t *testing.T, size int) string {
	t.Helper()
	const prefix = `{"log_version":"v3.0.0","type":"THOR message","meta":{"time":"2026-08-22T10:41:35Z","hostname":"HOST1","level":"Info","module":"Startup","scan_id":"scan-1"},"message":"`
	const suffix = `","fields":{}}`
	padding := size - len(prefix) - len(suffix) - 1
	if padding < 0 {
		t.Fatalf("a live record needs at least %d bytes, not %d", len(prefix)+len(suffix)+1, size)
	}
	return prefix + strings.Repeat("x", padding) + suffix
}

// writeLiveSpool writes one record of each size to path.
func writeLiveSpool(t *testing.T, path string, sizes ...int) {
	t.Helper()
	records := make([]string, 0, len(sizes))
	for _, size := range sizes {
		records = append(records, liveRecordOfSize(t, size))
	}
	writeLiveLines(t, path, records...)
}

// liveBatchRanges returns the source ranges of every committed batch in
// revision order.
func liveBatchRanges(t *testing.T, caseDir string) [][]liveSourceRange {
	t.Helper()
	batches, err := storage.ListLiveBatches(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	ranges := make([][]liveSourceRange, 0, len(batches))
	for _, batch := range batches {
		var metadata liveBatchMetadata
		if err := json.Unmarshal(batch.Metadata, &metadata); err != nil {
			t.Fatal(err)
		}
		if metadata.Revision != int64(len(ranges)+1) {
			t.Fatalf("batch %s has revision %d, want %d", batch.ID, metadata.Revision, len(ranges)+1)
		}
		ranges = append(ranges, metadata.Ranges)
	}
	return ranges
}

// liveQueryableRecords returns the event ID of every event a query of the
// case returns, keyed by "source:line", and fails on a record that is
// queryable twice.
func liveQueryableRecords(t *testing.T, caseDir string) map[string]string {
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
	records := make(map[string]string, len(result.Events))
	for _, event := range result.Events {
		record := fmt.Sprintf("%s:%d", event.SourceFile, event.SourceLine)
		if _, duplicate := records[record]; duplicate {
			t.Fatalf("record %s is queryable twice", record)
		}
		records[record] = event.EventID
	}
	return records
}

// liveRecordNames returns the sorted "source:line" keys of records.
func liveRecordNames(records map[string]string) []string {
	names := make([]string, 0, len(records))
	for name := range records {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
