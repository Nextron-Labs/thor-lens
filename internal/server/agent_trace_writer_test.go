package server

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/engine"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/status"
	_ "github.com/mattn/go-sqlite3"
)

// droppedTraceKind is the kind of the trace row that stands in for entries
// the incremental writer could not store before they left the ThinkingLog.
const droppedTraceKind = "trace_entries_dropped"

func newTraceWriterTest(t *testing.T, runID string) (string, *status.StatusStore, *engine.Engine, *AgentWorker) {
	t.Helper()
	caseDir := t.TempDir()
	store, err := status.NewStatusStore(caseDir)
	if err != nil {
		t.Fatalf("NewStatusStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.CreateRunWithScenarioID(runID, "scenario", "Scenario", "scenario.yaml", false); err != nil {
		t.Fatalf("CreateRunWithScenarioID() error = %v", err)
	}
	eng, err := engine.NewEngine(engine.EngineConfig{
		MCPServerURL: "http://127.0.0.1:8080/mcp",
		LLMProvider:  llm.ProviderOllama,
		LLMConfig:    llm.ProviderConfig{BaseURL: "http://127.0.0.1:11434", Model: "test"},
	})
	if err != nil {
		t.Fatalf("NewEngine() error = %v", err)
	}
	return caseDir, store, eng, &AgentWorker{runID: runID, statusStore: store}
}

func traceSummary(position int) string {
	return fmt.Sprintf("entry-%04d", position)
}

func addTraceEntries(eng *engine.Engine, first, last int) {
	for position := first; position <= last; position++ {
		eng.GetThinkingLog().AddStructured(engine.ThinkingEntry{
			Phase:   engine.PhaseQuerying,
			Summary: traceSummary(position),
		})
	}
}

// stallStatusWrites holds the status database's write lock from a second
// connection, so the incremental trace writer blocks on its next write (for up
// to the store's five-second busy timeout) and the ThinkingLog listener buffer
// fills deterministically. The returned function releases the lock.
func stallStatusWrites(t *testing.T, caseDir string) func() {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(caseDir, "agent_status.sqlite"))
	if err != nil {
		t.Fatalf("open status database: %v", err)
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatalf("open status connection: %v", err)
	}
	if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("take status write lock: %v", err)
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			if _, err := conn.ExecContext(context.Background(), "ROLLBACK"); err != nil {
				t.Errorf("release status write lock: %v", err)
			}
			_ = conn.Close()
			_ = db.Close()
		})
	}
	t.Cleanup(release)
	return release
}

// waitForStoredTrace waits until the newest stored trace row satisfies done.
// On a loaded machine the writer can store fewer than 20 rows a second, so
// the wait fails only once no new row arrives for testWaitTimeout.
func waitForStoredTrace(t *testing.T, store *status.StatusStore, runID string, done func(status.InvestigationTraceEntry) bool) {
	t.Helper()
	newest, progressed := int64(-1), time.Now()
	for {
		latest, err := store.GetInvestigationTrace(runID, 1)
		if err != nil {
			t.Fatalf("GetInvestigationTrace() error = %v", err)
		}
		if len(latest) == 1 && done(latest[0]) {
			return
		}
		if len(latest) == 1 && latest[0].Sequence != newest {
			newest, progressed = latest[0].Sequence, time.Now()
		}
		if time.Since(progressed) > testWaitTimeout {
			t.Fatalf("trace writer did not catch up; newest row = %#v", latest)
		}
		time.Sleep(time.Millisecond)
	}
}

func storedTrace(t *testing.T, store *status.StatusStore, runID string) []status.InvestigationTraceEntry {
	t.Helper()
	trace, err := store.GetInvestigationTrace(runID, 5000)
	if err != nil {
		t.Fatalf("GetInvestigationTrace() error = %v", err)
	}
	return trace
}

// traceAccounting checks that every one of the produced entries is accounted
// for exactly once in the stored trace: either as its own row at its true
// position, or inside a dropped-entries marker whose count covers it. It
// returns the number of entries the markers cover.
func traceAccounting(t *testing.T, trace []status.InvestigationTraceEntry, produced int) int {
	t.Helper()
	covered := make([]int, produced+1)
	misplaced, markerCovered := 0, 0
	for _, row := range trace {
		var position int
		if row.Kind != droppedTraceKind {
			if _, err := fmt.Sscanf(row.Summary, "entry-%d", &position); err == nil && position >= 1 && position <= produced {
				covered[position]++
			}
			if int64(position) != row.Sequence {
				misplaced++
			}
			continue
		}
		count, _ := row.Metadata["dropped_entries"].(float64)
		wantSummary := fmt.Sprintf("%d trace entries dropped", int(count))
		if count == 1 {
			wantSummary = "1 trace entry dropped"
		}
		if count < 1 || row.Summary != wantSummary {
			t.Errorf("marker at sequence %d = summary %q, dropped_entries %v; want %q", row.Sequence, row.Summary, row.Metadata["dropped_entries"], wantSummary)
			continue
		}
		for position := row.Sequence; position < row.Sequence+int64(count) && position <= int64(produced); position++ {
			covered[position]++
		}
		markerCovered += int(count)
	}
	lost, duplicated := 0, 0
	for position := 1; position <= produced; position++ {
		switch covered[position] {
		case 0:
			lost++
		case 1:
		default:
			duplicated++
		}
	}
	if misplaced > 0 || lost > 0 || duplicated > 0 {
		t.Errorf("stored trace of %d produced entries: %d rows, %d entries covered by dropped-entries markers; "+
			"%d rows not at their true position, %d entries lost without a marker, %d entries stored twice",
			produced, len(trace), markerCovered, misplaced, lost, duplicated)
	}
	return markerCovered
}

func TestInvestigationTraceWriterStoresEveryEntryInOrder(t *testing.T) {
	const runID = "run-trace-writer"
	_, store, eng, worker := newTraceWriterTest(t, runID)

	stop := worker.persistInvestigationTraceIncrementally(eng)
	addTraceEntries(eng, 1, 50)
	written := stop()

	if trace := storedTrace(t, store, runID); len(trace) != 50 {
		t.Fatalf("incremental writer stored %d rows, want 50", len(trace))
	}
	// The final repair pass is idempotent: running it twice changes nothing.
	for pass := 1; pass <= 2; pass++ {
		if err := worker.persistInvestigationTrace(eng, written); err != nil {
			t.Fatalf("persistInvestigationTrace() pass %d error = %v", pass, err)
		}
		trace := storedTrace(t, store, runID)
		if len(trace) != 50 {
			t.Fatalf("after repair pass %d: %d rows, want 50", pass, len(trace))
		}
		if markers := traceAccounting(t, trace, 50); markers != 0 {
			t.Fatalf("after repair pass %d: %d entries reported dropped, want none", pass, markers)
		}
	}
}

func TestInvestigationTraceWriterDrainsBufferedEntriesOnStop(t *testing.T) {
	const runID = "run-trace-drain"
	caseDir, store, eng, worker := newTraceWriterTest(t, runID)

	release := stallStatusWrites(t, caseDir)
	stop := worker.persistInvestigationTraceIncrementally(eng)
	addTraceEntries(eng, 1, 500)
	release()
	stop()

	// No repair pass: the writer itself must have stored everything that was
	// buffered when the subscription closed.
	trace := storedTrace(t, store, runID)
	if len(trace) != 500 {
		t.Fatalf("writer stored %d of 500 buffered entries before stop returned", len(trace))
	}
	traceAccounting(t, trace, 500)
}

func TestInvestigationTraceBurstBeyondListenerBufferIsNotLostSilently(t *testing.T) {
	tests := []struct {
		name     string
		produced int
		// wantDropped is the number of entries that cannot be restored: they
		// were skipped by the full listener buffer and are no longer in the
		// ThinkingLog's 1000-entry window when the run ends.
		wantDroppedAtLeast int
	}{
		{name: "dropped entries still in memory are restored", produced: 1200, wantDroppedAtLeast: 0},
		{name: "dropped entries no longer in memory are reported", produced: 3000, wantDroppedAtLeast: 999},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const runID = "run-trace-burst"
			caseDir, store, eng, worker := newTraceWriterTest(t, runID)

			release := stallStatusWrites(t, caseDir)
			stop := worker.persistInvestigationTraceIncrementally(eng)
			addTraceEntries(eng, 1, tt.produced)
			release()
			written := stop()
			beforeRepair := storedTrace(t, store, runID)
			if err := worker.persistInvestigationTrace(eng, written); err != nil {
				t.Fatalf("persistInvestigationTrace() error = %v", err)
			}
			trace := storedTrace(t, store, runID)

			// The repair pass must never replace a row the writer had stored.
			afterRepair := make(map[int64]string, len(trace))
			for _, row := range trace {
				afterRepair[row.Sequence] = row.Summary
			}
			overwritten := 0
			for _, row := range beforeRepair {
				if afterRepair[row.Sequence] != row.Summary {
					overwritten++
				}
			}
			if overwritten > 0 {
				t.Errorf("repair pass replaced %d of the %d rows the writer had stored", overwritten, len(beforeRepair))
			}

			dropped := traceAccounting(t, trace, tt.produced)
			switch {
			case tt.wantDroppedAtLeast == 0 && dropped != 0:
				t.Errorf("%d entries reported dropped, want every entry restored from memory", dropped)
			case dropped < tt.wantDroppedAtLeast:
				t.Errorf("%d entries reported dropped, want at least %d", dropped, tt.wantDroppedAtLeast)
			}
			if realRows := len(trace) - countMarkers(trace); realRows+dropped != tt.produced {
				t.Errorf("%d stored entries + %d reported dropped = %d, want %d produced", realRows, dropped, realRows+dropped, tt.produced)
			}
		})
	}
}

func countMarkers(trace []status.InvestigationTraceEntry) int {
	markers := 0
	for _, row := range trace {
		if row.Kind == droppedTraceKind {
			markers++
		}
	}
	return markers
}

func TestInvestigationTraceKeepsTrueOrderAfterDroppedEntries(t *testing.T) {
	const runID = "run-trace-order"
	caseDir, store, eng, worker := newTraceWriterTest(t, runID)

	// Phase 1: the writer is stalled while 1500 entries arrive, so the
	// listener buffer keeps about the first 1000 and skips the rest.
	release := stallStatusWrites(t, caseDir)
	stop := worker.persistInvestigationTraceIncrementally(eng)
	addTraceEntries(eng, 1, 1500)
	release()
	waitForStoredTrace(t, store, runID, func(newest status.InvestigationTraceEntry) bool {
		return newest.Sequence >= 1000
	})

	// Phase 2: 1100 more entries arrive at a pace the writer keeps up with.
	// They push every skipped entry out of the ThinkingLog's window.
	for first := 1501; first <= 2600; first += 100 {
		last := first + 99
		addTraceEntries(eng, first, last)
		want := traceSummary(last)
		waitForStoredTrace(t, store, runID, func(newest status.InvestigationTraceEntry) bool {
			return newest.Summary == want
		})
	}
	written := stop()
	if err := worker.persistInvestigationTrace(eng, written); err != nil {
		t.Fatalf("persistInvestigationTrace() error = %v", err)
	}

	trace := storedTrace(t, store, runID)
	dropped := traceAccounting(t, trace, 2600)
	if dropped < 499 || dropped > 500 {
		t.Errorf("%d entries reported dropped, want the 499 or 500 skipped while the writer was stalled", dropped)
	}
	for index := 1; index < len(trace); index++ {
		if trace[index].Sequence <= trace[index-1].Sequence {
			t.Fatalf("trace rows out of order at %d: sequence %d after %d", index, trace[index].Sequence, trace[index-1].Sequence)
		}
	}
}

// failTraceInsert makes SQLite reject storing the trace entry with the given
// summary, the way a full disk or I/O error would reject one write.
func failTraceInsert(t *testing.T, caseDir, summary string) {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(caseDir, "agent_status.sqlite"))
	if err != nil {
		t.Fatalf("open status database: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(fmt.Sprintf(`
		CREATE TRIGGER fail_trace_insert BEFORE INSERT ON agent_investigation_trace
		WHEN NEW.summary = '%s'
		BEGIN SELECT RAISE(ABORT, 'simulated trace write failure'); END`, summary)); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
}

func TestInvestigationTraceReportsEntryWhoseWriteFailed(t *testing.T) {
	const runID = "run-trace-write-fails"
	caseDir, store, eng, worker := newTraceWriterTest(t, runID)
	failTraceInsert(t, caseDir, traceSummary(3))

	stop := worker.persistInvestigationTraceIncrementally(eng)
	// 1100 entries: entry 3 has left the 1000-entry window by the end, so
	// the repair pass cannot restore it and must report it instead.
	for first := 1; first <= 1100; first += 100 {
		addTraceEntries(eng, first, first+99)
		want := traceSummary(first + 99)
		waitForStoredTrace(t, store, runID, func(newest status.InvestigationTraceEntry) bool {
			return newest.Summary == want
		})
	}
	written := stop()
	if err := worker.persistInvestigationTrace(eng, written); err != nil {
		t.Fatalf("persistInvestigationTrace() error = %v", err)
	}

	trace := storedTrace(t, store, runID)
	if dropped := traceAccounting(t, trace, 1100); dropped != 1 {
		t.Fatalf("%d entries reported dropped, want exactly the one whose write failed", dropped)
	}
}

func TestInvestigationTraceRestoresFailedWriteStillInMemory(t *testing.T) {
	const runID = "run-trace-write-restored"
	caseDir, store, eng, worker := newTraceWriterTest(t, runID)
	failTraceInsert(t, caseDir, traceSummary(3))

	stop := worker.persistInvestigationTraceIncrementally(eng)
	addTraceEntries(eng, 1, 50)
	written := stop()
	if trace := storedTrace(t, store, runID); len(trace) != 49 {
		t.Fatalf("writer stored %d rows, want 49 without the entry whose write failed", len(trace))
	}

	db, err := sql.Open("sqlite3", filepath.Join(caseDir, "agent_status.sqlite"))
	if err != nil {
		t.Fatalf("open status database: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec("DROP TRIGGER fail_trace_insert"); err != nil {
		t.Fatalf("drop failure trigger: %v", err)
	}
	if err := worker.persistInvestigationTrace(eng, written); err != nil {
		t.Fatalf("persistInvestigationTrace() error = %v", err)
	}

	trace := storedTrace(t, store, runID)
	if dropped := traceAccounting(t, trace, 50); dropped != 0 || len(trace) != 50 {
		t.Fatalf("after repair: %d rows, %d entries reported dropped; want all 50 entries restored", len(trace), dropped)
	}
}

func TestIncrementalTraceSkipMergesTouchingRanges(t *testing.T) {
	at := time.Date(2026, time.October, 1, 12, 0, 0, 0, time.UTC)
	var written incrementalTrace
	written.skip(5, 4, at)                     // empty range: ignored
	written.skip(3, 4, at)                     // entries 3-4 skipped, revealed by entry 5
	written.skip(5, 5, at.Add(time.Second))    // entry 5's write failed
	written.skip(8, 9, at.Add(2*time.Second))  // a separate gap
	written.skip(9, 10, at.Add(3*time.Second)) // overlaps the previous range

	want := []traceSequenceRange{
		{first: 3, last: 5, at: at},
		{first: 8, last: 10, at: at.Add(2 * time.Second)},
	}
	if !reflect.DeepEqual(written.unstored, want) {
		t.Fatalf("unstored ranges = %+v, want %+v", written.unstored, want)
	}
}
