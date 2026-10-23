package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// OpenLive completes or rolls back a rebuild that a crash interrupted, using
// the journal, the staged replacement generation, the current generation and
// the retired one. Any other combination is refused as corrupt and left in
// place. TestLiveCaseRecoversInterruptedRebuildBatchSwap covers the crashes
// after the previous generation was retired and after the replacement was
// moved into place.
func TestOpenLiveRecoversOrRefusesAnInterruptedRebuild(t *testing.T) {
	const otherBatchID = "r000000000002-000000000000000000000000"
	both := []string{"kept.jsonl", "removed.jsonl"}
	untouched := []string{"current", "stage", "journal"}
	withJournal := func(mutate func(*liveRebuildJournal)) func(*testing.T, liveRebuildFixture) {
		return func(t *testing.T, f liveRebuildFixture) { f.writeJournal(t, mutate) }
	}
	tests := []struct {
		name        string
		crash       func(t *testing.T, f liveRebuildFixture)
		wantSources []string // nil: OpenLive refuses the case as corrupt
		wantLayout  []string
	}{
		{
			name:        "journal written, nothing swapped",
			crash:       withJournal(nil),
			wantSources: []string{"kept.jsonl"}, wantLayout: []string{"current"},
		},
		{
			name: "replacement lost before the swap",
			crash: func(t *testing.T, f liveRebuildFixture) {
				f.writeJournal(t, nil)
				f.remove(t, f.stage)
			},
			wantSources: both, wantLayout: []string{"current"},
		},
		{
			name: "replacement lost after the previous generation was retired",
			crash: func(t *testing.T, f liveRebuildFixture) {
				f.writeJournal(t, nil)
				f.rename(t, f.current, f.backup)
				f.remove(t, f.stage)
			},
			wantSources: both, wantLayout: []string{"current"},
		},
		{
			name:        "stage left without a journal",
			crash:       func(t *testing.T, f liveRebuildFixture) {},
			wantSources: both, wantLayout: []string{"current"},
		},
		{
			name:       "retired generation left without a journal",
			crash:      func(t *testing.T, f liveRebuildFixture) { f.copyCurrentToBackup(t) },
			wantLayout: []string{"current", "backup"},
		},
		{
			name: "replacement staged while both generations exist",
			crash: func(t *testing.T, f liveRebuildFixture) {
				f.writeJournal(t, nil)
				f.copyCurrentToBackup(t)
			},
			wantLayout: []string{"current", "stage", "backup", "journal"},
		},
		{
			name: "replacement staged without a generation to retire",
			crash: func(t *testing.T, f liveRebuildFixture) {
				f.writeJournal(t, nil)
				f.remove(t, f.current)
			},
			wantLayout: []string{"stage", "journal"},
		},
		{name: "staged replacement differs from the journal", crash: withJournal(func(j *liveRebuildJournal) {
			j.BatchIDs = append(j.BatchIDs, otherBatchID)
		}), wantLayout: untouched},
		{
			name: "retired generation is not a directory",
			crash: func(t *testing.T, f liveRebuildFixture) {
				f.writeJournal(t, nil)
				if err := os.WriteFile(f.backup, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantLayout: []string{"current", "stage", "backup", "journal"},
		},
		{
			name: "both generations and no replacement",
			crash: func(t *testing.T, f liveRebuildFixture) {
				f.writeJournal(t, nil)
				f.remove(t, f.stage)
				f.copyCurrentToBackup(t)
			},
			wantLayout: []string{"current", "backup", "journal"},
		},
		{
			name: "no generation and no replacement",
			crash: func(t *testing.T, f liveRebuildFixture) {
				f.writeJournal(t, nil)
				f.remove(t, f.stage)
				f.remove(t, f.current)
			},
			wantLayout: []string{"journal"},
		},
		{name: "journal of another version", crash: withJournal(func(j *liveRebuildJournal) { j.Version++ }), wantLayout: untouched},
		{name: "journal of another session", crash: withJournal(func(j *liveRebuildJournal) { j.SessionID = "other" }), wantLayout: untouched},
		{name: "journal of another case", crash: withJournal(func(j *liveRebuildJournal) { j.CaseName = "other" }), wantLayout: untouched},
		{name: "journal without batches", crash: withJournal(func(j *liveRebuildJournal) { j.BatchIDs = nil }), wantLayout: untouched},
		{name: "journal with unsorted batches", crash: withJournal(func(j *liveRebuildJournal) {
			j.BatchIDs = []string{otherBatchID, j.BatchIDs[0]}
		}), wantLayout: untouched},
		{name: "journal with a repeated batch", crash: withJournal(func(j *liveRebuildJournal) {
			j.BatchIDs = []string{j.BatchIDs[0], j.BatchIDs[0]}
		}), wantLayout: untouched},
		{name: "journal with an empty batch ID", crash: withJournal(func(j *liveRebuildJournal) {
			j.BatchIDs = []string{"", j.BatchIDs[0]}
		}), wantLayout: untouched},
		{
			name: "journal is not JSON",
			crash: func(t *testing.T, f liveRebuildFixture) {
				if err := os.WriteFile(f.journalPath, []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantLayout: untouched,
		},
		{
			name: "journal is a symlink",
			crash: func(t *testing.T, f liveRebuildFixture) {
				target := filepath.Join(filepath.Dir(f.journalPath), "journal-target.json")
				if err := writeAtomicJSON(target, f.journal, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, f.journalPath); err != nil {
					t.Fatal(err)
				}
			},
			wantLayout: untouched,
		},
	}
	template := newLiveRebuildFixture(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := template.clone(t)
			tt.crash(t, f)
			live, err := OpenLive(f.config)
			if got := f.layout(t); !reflect.DeepEqual(got, tt.wantLayout) {
				t.Fatalf("layout after OpenLive = %v, want %v (error = %v)", got, tt.wantLayout, err)
			}
			if tt.wantSources == nil {
				if !errors.Is(err, ErrLiveStateCorrupt) {
					t.Fatalf("OpenLive() error = %v, want %v", err, ErrLiveStateCorrupt)
				}
				return
			}
			if err != nil {
				t.Fatalf("OpenLive() error = %v", err)
			}
			assertLiveSources(t, f.config.CaseDir, live.Snapshot(), tt.wantSources)
			reopened, err := OpenLive(f.config)
			if err != nil {
				t.Fatalf("OpenLive(again) error = %v", err)
			}
			if first, again := live.Snapshot(), reopened.Snapshot(); again.Revision != first.Revision ||
				!reflect.DeepEqual(again.Sources, first.Sources) || !reflect.DeepEqual(again.Result, first.Result) {
				t.Fatalf("second recovery changed the case:\nfirst: %#v\nagain: %#v", first, again)
			}
		})
	}
}

// Rebuild refuses a checkpoint that does not omit a projected source, that
// moves a retained source backwards, or that arrives while an earlier
// rebuild's journal, stage or retired generation remains. A refusal changes
// nothing and does not put the case into the failed state.
func TestLiveRebuildRefusesACheckpointThatCannotReplaceTheProjection(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "rebuild-refusals")
	keptPath := filepath.Join(root, "kept.jsonl")
	removedPath := filepath.Join(root, "removed.jsonl")
	writeLiveLines(t, keptPath, liveTimedAssessment)
	writeLiveLines(t, removedPath, liveUntimedAssessment)
	const sessionID = "session-rebuild-refusals"
	live, err := OpenLive(LiveConfig{CaseName: "rebuild-refusals", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	keptOnly := func() LiveCheckpoint {
		return liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, keptPath, 1))
	}
	if _, err := live.Rebuild(context.Background(), keptOnly()); !errors.Is(err, ErrLiveCaseConflict) {
		t.Fatalf("Rebuild(before the first batch) error = %v, want %v", err, ErrLiveCaseConflict)
	}
	bothSources := liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, keptPath, 1), liveRebuildSource(t, removedPath, 1))
	before, err := live.Apply(context.Background(), bothSources)
	if err != nil {
		t.Fatal(err)
	}

	stageRoot, backupDir, journalPath := liveRebuildPaths(caseDir)
	withKept := func(mutate func(*LiveSource)) func() LiveCheckpoint {
		return func() LiveCheckpoint {
			checkpoint := keptOnly()
			mutate(&checkpoint.Sources[0])
			return checkpoint
		}
	}
	tests := []struct {
		name       string
		checkpoint func() LiveCheckpoint
		leftover   string // a file or directory an earlier rebuild left behind
		want       error
		wantText   string
	}{
		{name: "keeps every projected source", checkpoint: func() LiveCheckpoint { return bothSources },
			want: ErrLiveRebuildInvalid, wantText: "must omit at least one projected source"},
		{name: "receiver no longer open", checkpoint: func() LiveCheckpoint {
			return liveRebuildCheckpoint(t, sessionID, "finalizing", liveRebuildSource(t, keptPath, 1))
		}, want: ErrLiveRebuildInvalid},
		{name: "another session", checkpoint: func() LiveCheckpoint {
			checkpoint := keptOnly()
			checkpoint.SessionID = "other"
			return checkpoint
		}, want: ErrLiveCaseConflict},
		{name: "ingestion of another session", checkpoint: func() LiveCheckpoint {
			checkpoint := keptOnly()
			checkpoint.Ingestion.SessionID = "other"
			return checkpoint
		}, want: ErrLiveCaseConflict},
		{name: "no ingestion metadata", checkpoint: func() LiveCheckpoint {
			checkpoint := keptOnly()
			checkpoint.Ingestion = nil
			return checkpoint
		}, want: ErrLiveCaseConflict},
		{name: "retained source moved backwards", checkpoint: withKept(func(s *LiveSource) { s.CommittedBytes = 10 }),
			want: ErrLiveSourceChanged, wantText: "moved backwards"},
		{name: "retained source lost receiver records", checkpoint: withKept(func(s *LiveSource) { s.CommittedRecords = 0 }),
			want: ErrLiveSourceChanged, wantText: "moved backwards"},
		{name: "retained source changed format", checkpoint: withKept(func(s *LiveSource) { s.Fallback = true }),
			want: ErrLiveSourceChanged, wantText: "changed format"},
		{name: "retained source path is relative", checkpoint: withKept(func(s *LiveSource) { s.Path = "kept.jsonl" }),
			want: ErrLiveSourceChanged, wantText: "source path is invalid"},
		{name: "duplicate source", checkpoint: func() LiveCheckpoint {
			checkpoint := keptOnly()
			checkpoint.Sources = append(checkpoint.Sources, checkpoint.Sources[0])
			return checkpoint
		}, want: ErrLiveSourceChanged, wantText: "duplicate source name"},
		{name: "journal of an earlier rebuild remains", checkpoint: keptOnly, leftover: journalPath, want: ErrLiveProjectionFail},
		{name: "stage of an earlier rebuild remains", checkpoint: keptOnly, leftover: stageRoot, want: ErrLiveProjectionFail},
		{name: "retired generation of an earlier rebuild remains", checkpoint: keptOnly, leftover: backupDir, want: ErrLiveProjectionFail},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.leftover == journalPath {
				if err := os.WriteFile(journalPath, []byte("{}"), 0o600); err != nil {
					t.Fatal(err)
				}
			} else if tt.leftover != "" {
				if err := os.Mkdir(tt.leftover, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := live.Rebuild(context.Background(), tt.checkpoint()); !errors.Is(err, tt.want) ||
				!strings.Contains(err.Error(), tt.wantText) {
				t.Fatalf("Rebuild() error = %v, want %v (%q)", err, tt.want, tt.wantText)
			}
			if after := live.Snapshot(); after.Revision != before.Revision || !reflect.DeepEqual(after.Sources, before.Sources) {
				t.Fatalf("snapshot after a refused rebuild = %#v, want %#v", after, before)
			}
			for _, path := range []string{stageRoot, backupDir, journalPath} {
				if _, err := os.Lstat(path); (path == tt.leftover) != (err == nil) {
					t.Fatalf("rebuild path %s after a refused rebuild: %v (leftover %q)", path, err, tt.leftover)
				}
			}
			if tt.leftover != "" {
				if err := os.Remove(tt.leftover); err != nil {
					t.Fatal(err)
				}
			}
		})
	}

	rebuilt, err := live.Rebuild(context.Background(), keptOnly())
	if err != nil {
		t.Fatalf("Rebuild(valid after refusals) error = %v", err)
	}
	assertLiveSources(t, caseDir, rebuilt, []string{"kept.jsonl"})
	if _, err := live.Finalize(context.Background(), liveRebuildCheckpoint(t, sessionID, "finalizing", liveRebuildSource(t, keptPath, 1))); err != nil {
		t.Fatalf("Finalize() error = %v", err)
	}
	if snapshot, err := live.Rebuild(context.Background(), liveRebuildCheckpoint(t, sessionID, "open")); !errors.Is(err, ErrLiveCasePublished) ||
		snapshot.Lifecycle != "published" || len(snapshot.Sources) != 1 {
		t.Fatalf("Rebuild(published case) snapshot = %#v, error = %v; want %v", snapshot, err, ErrLiveCasePublished)
	}
}

// A rebuild cancelled before its replacement is published discards the
// stage and leaves the projection and the case usable.
func TestLiveRebuildCancelledBeforePublicationLeavesTheProjectionUntouched(t *testing.T) {
	tests := []struct {
		name string
		ctx  func(stageRoot string) context.Context
	}{
		{name: "before staging", ctx: func(string) context.Context {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx
		}},
		{name: "while staging", ctx: func(stageRoot string) context.Context {
			return cancelOncePathExists{Context: context.Background(), path: stageRoot}
		}},
		{name: "after staging", ctx: func(stageRoot string) context.Context {
			return cancelOncePathExists{Context: context.Background(), path: filepath.Join(stageRoot, "events", "batches")}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			caseDir := filepath.Join(root, "cancelled-rebuild")
			keptPath := filepath.Join(root, "kept.jsonl")
			removedPath := filepath.Join(root, "removed.jsonl")
			writeLiveLines(t, keptPath, liveTimedAssessment)
			writeLiveLines(t, removedPath, liveUntimedAssessment)
			const sessionID = "session-cancelled-rebuild"
			live, err := OpenLive(LiveConfig{CaseName: "cancelled-rebuild", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"})
			if err != nil {
				t.Fatal(err)
			}
			before, err := live.Apply(context.Background(), liveRebuildCheckpoint(t, sessionID, "open",
				liveRebuildSource(t, keptPath, 1), liveRebuildSource(t, removedPath, 1)))
			if err != nil {
				t.Fatal(err)
			}
			keptOnly := liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, keptPath, 1))
			stageRoot, backupDir, journalPath := liveRebuildPaths(caseDir)

			if _, err := live.Rebuild(tt.ctx(stageRoot), keptOnly); !errors.Is(err, context.Canceled) {
				t.Fatalf("Rebuild(cancelled) error = %v, want %v", err, context.Canceled)
			}
			for _, path := range []string{stageRoot, backupDir, journalPath} {
				if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Fatalf("cancelled rebuild left %s: %v", path, err)
				}
			}
			assertLiveSources(t, caseDir, live.Snapshot(), []string{"kept.jsonl", "removed.jsonl"})
			if after := live.Snapshot(); after.Revision != before.Revision {
				t.Fatalf("revision after a cancelled rebuild = %d, want %d", after.Revision, before.Revision)
			}
			rebuilt, err := live.Rebuild(context.Background(), keptOnly)
			if err != nil {
				t.Fatalf("Rebuild(after cancellation) error = %v", err)
			}
			assertLiveSources(t, caseDir, rebuilt, []string{"kept.jsonl"})
		})
	}
}

// A rebuild drops everything the removed source contributed: its events,
// diagnostics, host name, object types and time range. A rebuild that removes
// the last source with diagnostics removes the diagnostics report.
func TestLiveRebuildDropsEverythingTheRemovedSourceContributed(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "rebuild-contributions")
	keptPath := filepath.Join(root, "kept.jsonl")
	removedPath := filepath.Join(root, "removed.jsonl")
	removedRecord := strings.NewReplacer(
		"HOST1", "HOST2", "2026-08-21T09:00:00Z", "2026-08-25T09:00:00Z", "timed.exe", "removed.exe",
	).Replace(liveTimedAssessment)
	writeLiveLines(t, keptPath, liveTimedAssessment, liveBrokenRecord)
	writeLiveLines(t, removedPath, removedRecord, liveBrokenRecord)
	const sessionID = "session-rebuild-contributions"
	config := LiveConfig{CaseName: "rebuild-contributions", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"}
	live, err := OpenLive(config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := live.Apply(context.Background(), liveRebuildCheckpoint(t, sessionID, "open",
		liveRebuildSource(t, keptPath, 2), liveRebuildSource(t, removedPath, 2))); err != nil {
		t.Fatal(err)
	}
	reportPath := filepath.Join(caseDir, importDiagnosticReportName)
	assertLiveContributions(t, caseDir, liveContributions{
		hostnames: []string{"HOST1", "HOST2"}, files: 2, diagnostics: 2,
		minTs: "2026-08-21T09:00:00Z", maxTs: "2026-08-25T09:00:00Z",
		reportSources: []string{"kept.jsonl", "removed.jsonl"},
	})

	if _, err := live.Rebuild(context.Background(), liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, keptPath, 2))); err != nil {
		t.Fatalf("Rebuild(kept only) error = %v", err)
	}
	keptOnly := liveContributions{
		hostnames: []string{"HOST1"}, files: 1, diagnostics: 1,
		minTs: "2026-08-21T09:00:00Z", maxTs: "2026-08-21T09:00:00Z",
		reportSources: []string{"kept.jsonl"},
	}
	assertLiveContributions(t, caseDir, keptOnly)
	if got, want := liveRecordNames(liveQueryableRecords(t, caseDir)), []string{"kept.jsonl:1", "kept.jsonl:2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("queryable records after the rebuild = %v, want %v", got, want)
	}
	report := readLiveFile(t, reportPath)
	if _, err := OpenLive(config); err != nil {
		t.Fatalf("OpenLive(after rebuild) error = %v", err)
	}
	assertLiveContributions(t, caseDir, keptOnly)
	if reopened := readLiveFile(t, reportPath); !bytes.Equal(reopened, report) {
		t.Fatalf("diagnostics report changed on reopen:\n got: %q\nwant: %q", reopened, report)
	}

	if _, err := live.Rebuild(context.Background(), liveRebuildCheckpoint(t, sessionID, "open")); err != nil {
		t.Fatalf("Rebuild(no sources) error = %v", err)
	}
	assertLiveContributions(t, caseDir, liveContributions{})
}

// A rebuild parses every retained source again from its first byte, in
// batches bounded like those of Apply, and takes in what the receiver
// committed since the last Apply. Retained records keep their event IDs.
func TestLiveRebuildRestagesRetainedSourcesInBoundedBatches(t *testing.T) {
	root := t.TempDir()
	caseDir := filepath.Join(root, "bounded-rebuild")
	keptPath := filepath.Join(root, "kept.jsonl")
	removedPath := filepath.Join(root, "removed.jsonl")
	writeLiveSpool(t, keptPath, 400, 400, 400)
	writeLiveSpool(t, removedPath, 400)
	const sessionID = "session-bounded-rebuild"
	live, err := OpenLive(LiveConfig{
		CaseName: "bounded-rebuild", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC", MaxBatchBytes: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, keptPath, 3), liveRebuildSource(t, removedPath, 1))
	for apply := 1; ; apply++ {
		snapshot, err := live.Apply(context.Background(), checkpoint)
		if err != nil || apply > 2 {
			t.Fatalf("Apply(%d) snapshot = %#v, error = %v", apply, snapshot, err)
		}
		if snapshot.CaughtUp {
			break
		}
	}
	before := liveQueryableRecords(t, caseDir)

	appendLiveLines(t, keptPath, liveRecordOfSize(t, 400), liveRecordOfSize(t, 400))
	rebuilt, err := live.Rebuild(context.Background(), liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, keptPath, 5)))
	if err != nil {
		t.Fatalf("Rebuild() error = %v", err)
	}
	wantCursor := LiveSourceCursor{Name: "kept.jsonl", Bytes: 2000, Lines: 5, ReceiverRecords: 5}
	if rebuilt.Revision != 3 || !rebuilt.CaughtUp || len(rebuilt.Sources) != 1 || rebuilt.Sources[0] != wantCursor {
		t.Fatalf("rebuilt snapshot = %#v, want revision 3 and cursor %#v", rebuilt, wantCursor)
	}
	wantRanges := [][]liveSourceRange{
		{{Name: "kept.jsonl", StartByte: 0, EndByte: 800, StartLine: 0, EndLine: 2}},
		{{Name: "kept.jsonl", StartByte: 800, EndByte: 1600, StartLine: 2, EndLine: 4}},
		{{Name: "kept.jsonl", StartByte: 1600, EndByte: 2000, StartLine: 4, EndLine: 5, ReceiverRecordsAfter: 5, CaughtUp: true}},
	}
	if got := liveBatchRanges(t, caseDir); !reflect.DeepEqual(got, wantRanges) {
		t.Fatalf("rebuilt batch ranges:\n got: %#v\nwant: %#v", got, wantRanges)
	}
	after := liveQueryableRecords(t, caseDir)
	if got, want := liveRecordNames(after), []string{
		"kept.jsonl:1", "kept.jsonl:2", "kept.jsonl:3", "kept.jsonl:4", "kept.jsonl:5",
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("queryable records after the rebuild = %v, want %v", got, want)
	}
	for _, record := range []string{"kept.jsonl:1", "kept.jsonl:2", "kept.jsonl:3"} {
		if after[record] != before[record] {
			t.Fatalf("event ID of %s changed from %s to %s", record, before[record], after[record])
		}
	}
}

// liveRebuildFixture is a live case of two sources and a staged rebuild that
// removes one of them, exactly as stageLiveRebuild leaves it before the
// rebuild is journaled. Tests then arrange what a crash at a later step
// leaves behind.
type liveRebuildFixture struct {
	root        string
	config      LiveConfig
	journal     liveRebuildJournal
	current     string // the queryable generation, events/batches
	stage       string // the root of the staged replacement generation
	backup      string // where the swap retires the previous generation
	journalPath string
}

func newLiveRebuildFixture(t *testing.T) liveRebuildFixture {
	t.Helper()
	root := t.TempDir()
	caseDir := filepath.Join(root, "rebuild-recovery")
	keptPath := filepath.Join(root, "kept.jsonl")
	removedPath := filepath.Join(root, "removed.jsonl")
	writeLiveLines(t, keptPath, liveTimedAssessment)
	writeLiveLines(t, removedPath, liveUntimedAssessment)
	const sessionID = "session-rebuild-recovery"
	config := LiveConfig{CaseName: "rebuild-recovery", CaseDir: caseDir, SessionID: sessionID, LogTimezone: "UTC"}
	live, err := OpenLive(config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := live.Apply(context.Background(), liveRebuildCheckpoint(t, sessionID, "open",
		liveRebuildSource(t, keptPath, 1), liveRebuildSource(t, removedPath, 1))); err != nil {
		t.Fatal(err)
	}
	live.mu.Lock()
	_, journal, err := live.stageLiveRebuild(context.Background(), liveRebuildCheckpoint(t, sessionID, "open", liveRebuildSource(t, keptPath, 1)))
	live.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	return liveRebuildFixture{root: root, config: config, journal: journal}.at(root)
}

// clone copies the fixture into a new directory, which is faster than
// building it again for every test.
func (f liveRebuildFixture) clone(t *testing.T) liveRebuildFixture {
	t.Helper()
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(f.root)); err != nil {
		t.Fatal(err)
	}
	return f.at(root)
}

func (f liveRebuildFixture) at(root string) liveRebuildFixture {
	f.root = root
	f.config.CaseDir = filepath.Join(root, f.config.CaseName)
	f.current = filepath.Join(f.config.CaseDir, "events", "batches")
	f.stage, f.backup, f.journalPath = liveRebuildPaths(f.config.CaseDir)
	return f
}

// writeJournal commits the staged rebuild's journal, changed by mutate.
func (f liveRebuildFixture) writeJournal(t *testing.T, mutate func(*liveRebuildJournal)) {
	t.Helper()
	journal := f.journal
	journal.BatchIDs = append([]string(nil), f.journal.BatchIDs...)
	if mutate != nil {
		mutate(&journal)
	}
	if err := writeAtomicJSON(f.journalPath, journal, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f liveRebuildFixture) rename(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

func (f liveRebuildFixture) remove(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

func (f liveRebuildFixture) copyCurrentToBackup(t *testing.T) {
	t.Helper()
	if err := os.CopyFS(f.backup, os.DirFS(f.current)); err != nil {
		t.Fatal(err)
	}
}

// layout names the rebuild paths that exist.
func (f liveRebuildFixture) layout(t *testing.T) []string {
	t.Helper()
	var present []string
	for _, entry := range []struct{ name, path string }{
		{"current", f.current}, {"stage", f.stage}, {"backup", f.backup}, {"journal", f.journalPath},
	} {
		if _, err := os.Lstat(entry.path); err == nil {
			present = append(present, entry.name)
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	return present
}

// cancelOncePathExists reports cancellation from the moment path exists. A
// rebuild checks its context before it stages, before each staged batch and
// once the stage is complete, so the path chooses the step it is cancelled at.
type cancelOncePathExists struct {
	context.Context
	path string
}

func (c cancelOncePathExists) Err() error {
	if _, err := os.Lstat(c.path); err == nil {
		return context.Canceled
	}
	return c.Context.Err()
}

// assertLiveSources checks that the snapshot, meta.json and a query of the
// case all hold exactly one record of each source.
func assertLiveSources(t *testing.T, caseDir string, snapshot LiveSnapshot, sources []string) {
	t.Helper()
	snapshotSources := make([]string, 0, len(snapshot.Sources))
	records := make([]string, 0, len(sources))
	for _, source := range snapshot.Sources {
		snapshotSources = append(snapshotSources, source.Name)
	}
	for _, source := range sources {
		records = append(records, source+":1")
	}
	if !reflect.DeepEqual(snapshotSources, sources) || snapshot.Result.SourceRecords != int64(len(sources)) {
		t.Fatalf("snapshot sources = %v with %d records, want %v", snapshotSources, snapshot.Result.SourceRecords, sources)
	}
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil || !reflect.DeepEqual(meta.SourceFiles, sources) {
		t.Fatalf("meta.json source files = %v, error = %v; want %v", meta.SourceFiles, err, sources)
	}
	if got := liveRecordNames(liveQueryableRecords(t, caseDir)); !reflect.DeepEqual(got, records) {
		t.Fatalf("queryable records = %v, want %v", got, records)
	}
}

// liveContributions is what meta.json and the diagnostics report say about
// the sources of a case. The zero value describes a case without sources.
type liveContributions struct {
	hostnames     []string
	files         int64 // events of object type "file"
	diagnostics   int64
	minTs, maxTs  string
	reportSources []string // source of each diagnostics report line
}

func assertLiveContributions(t *testing.T, caseDir string, want liveContributions) {
	t.Helper()
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	formatTs := func(ts *time.Time) string {
		if ts == nil {
			return ""
		}
		return ts.UTC().Format(time.RFC3339)
	}
	wantReport := ""
	if want.diagnostics > 0 {
		wantReport = importDiagnosticReportName
	}
	if strings.Join(meta.Hostnames, ",") != strings.Join(want.hostnames, ",") || meta.ObjectTypeCounts["file"] != want.files ||
		meta.ObjectTypeCounts["unparsed record"] != want.diagnostics || meta.ImportDiagnostics != want.diagnostics ||
		meta.ParseErrorReport != wantReport || formatTs(meta.MinTs) != want.minTs || formatTs(meta.MaxTs) != want.maxTs {
		t.Fatalf("meta.json = hosts %v, object types %v, diagnostics %d (%q), range %s..%s; want %#v",
			meta.Hostnames, meta.ObjectTypeCounts, meta.ImportDiagnostics, meta.ParseErrorReport,
			formatTs(meta.MinTs), formatTs(meta.MaxTs), want)
	}

	report, err := os.ReadFile(filepath.Join(caseDir, importDiagnosticReportName))
	if len(want.reportSources) == 0 {
		if !os.IsNotExist(err) {
			t.Fatalf("diagnostics report of a case without diagnostics: %d bytes, error = %v", len(report), err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if want := concatenatedLiveDiagnostics(t, caseDir); !bytes.Equal(report, want) {
		t.Fatalf("diagnostics report:\n got: %q\nwant: %q", report, want)
	}
	var sources []string
	for _, line := range bytes.Split(bytes.TrimSuffix(report, []byte("\n")), []byte("\n")) {
		var record ImportDiagnosticRecord
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		sources = append(sources, record.SourceFile)
	}
	if !reflect.DeepEqual(sources, want.reportSources) {
		t.Fatalf("diagnostics report sources = %v, want %v", sources, want.reportSources)
	}
}
