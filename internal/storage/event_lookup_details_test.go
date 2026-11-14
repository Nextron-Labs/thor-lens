package storage

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// writeDetailCase writes count events that vary every detail column (absent
// and present raw fields and observation times, hosts, modules, scans, source
// lines) and returns the engine and the event IDs in write order.
func writeDetailCase(t *testing.T, count int) (*DuckDBEngine, []string) {
	t.Helper()
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	base := time.Date(2026, 1, 8, 14, 0, 0, 0, time.UTC)
	ids := make([]string, 0, count)
	for i := range count {
		ts := base.Add(time.Duration(i) * time.Second)
		objectID := fmt.Sprintf(`file:C:\Temp\detail-%05d.exe`, i)
		event := timeline.Event{
			EventID:  timeline.GenerateEventID("details", objectID, "file", "MODIFIED", ts),
			ObjectID: objectID, Ts: ts, TsPrecision: "second", TimeKind: "MODIFIED",
			TimeBasis: timeline.TimeBasisOccurrence, ObjectType: "file",
			Title: fmt.Sprintf("detail-%05d.exe", i), Entity: objectID,
			RawObject: fmt.Sprintf(`{"type":"file","path":"C:\\Temp\\detail-%05d.exe"}`, i),
			Score:     i % 101, Hostname: fmt.Sprintf("host-%d", i%3), Level: "Warning",
			Module: "Filescan", ScanID: fmt.Sprintf("scan-%d", i%2), RecordKind: "assessment",
			SourceFile: "audit.jsonl", SourceLine: int64(i + 1),
		}
		if i%2 == 0 {
			event.RawReasons = `[{"summary":"Suspicious file","signature":{"score":70}}]`
			event.RawReferences = `[{"target_id":"File:C:\\Temp","relation_name":"parent"}]`
			event.RawRecord = fmt.Sprintf(`{"id":%q}`, objectID)
			observed := ts.Add(time.Minute)
			event.ObservedAt = &observed
		}
		if err := writer.Write(event); err != nil {
			t.Fatalf("write event %d: %v", i, err)
		}
		ids = append(ids, event.EventID)
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush events: %v", err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	return engine, ids
}

// logEventStatements makes every idle connection of the engine log the
// statements it runs and returns a function that counts the logged statements
// that read the events view.
func logEventStatements(t *testing.T, engine *DuckDBEngine) func() int {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "queries.log")
	setLogPath := func(ctx context.Context, path string) error {
		statement := fmt.Sprintf("SET log_query_path = '%s'", strings.ReplaceAll(path, "'", "''"))
		conns := make([]*sql.Conn, 0, 2)
		defer func() {
			for _, conn := range conns {
				_ = conn.Close()
			}
		}()
		for range max(engine.db.Stats().OpenConnections, 1) {
			conn, err := engine.db.Conn(ctx)
			if err != nil {
				return fmt.Errorf("take a DuckDB connection: %w", err)
			}
			conns = append(conns, conn)
			if _, err := conn.ExecContext(ctx, statement); err != nil {
				return err
			}
		}
		return nil
	}
	if err := setLogPath(t.Context(), logPath); err != nil {
		t.Fatalf("enable the DuckDB query log: %v", err)
	}
	// DuckDB holds the log open for writing, and Windows lets nobody else
	// read or delete such a file. An empty path closes it: stop logging before
	// the log is read and before the temporary directory is removed.
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		if err := setLogPath(context.Background(), ""); err != nil {
			t.Errorf("stop the DuckDB query log: %v", err)
		}
	}
	t.Cleanup(stop)
	return func() int {
		t.Helper()
		stop()
		logged, err := os.ReadFile(logPath)
		if os.IsNotExist(err) {
			return 0
		}
		if err != nil {
			t.Fatalf("read the DuckDB query log: %v", err)
		}
		return strings.Count(string(logged), "FROM events")
	}
}

func TestGetEventDetailsContextMatchesGetEventDetail(t *testing.T) {
	engine, stored := writeDetailCase(t, 1100)
	unknown := []string{"ffffffffffffffff", "not-an-event-id", "x' OR '1'='1", ""}

	for name, test := range map[string]struct {
		ids        []string
		want       []string
		statements int
	}{
		"nothing asked":     {nil, nil, 0},
		"one stored":        {stored[:1], stored[:1], 1},
		"unknown ignored":   {append(slices.Clone(stored[:3]), unknown...), stored[:3], 1},
		"repeats read once": {append(slices.Clone(stored[:40]), stored[:40]...), stored[:40], 1},
		// 1,100 IDs are bound as one packed parameter, still one statement.
		"long list": {append(slices.Clone(stored), unknown...), stored, 1},
	} {
		t.Run(name, func(t *testing.T) {
			statements := logEventStatements(t, engine)
			got, err := engine.GetEventDetailsContext(context.Background(), test.ids)
			if err != nil {
				t.Fatalf("GetEventDetailsContext() error = %v", err)
			}
			if n := statements(); n != test.statements {
				t.Errorf("GetEventDetailsContext(%d IDs) ran %d statements, want %d", len(test.ids), n, test.statements)
			}
			if len(got) != len(test.want) {
				t.Fatalf("GetEventDetailsContext() returned %d events, want %d", len(got), len(test.want))
			}
			for index, id := range test.want {
				if got[id] == nil {
					t.Fatalf("GetEventDetailsContext() lacks %s", id)
				}
				// Each single lookup is a scan of its own: compare a sample of a long list.
				if len(test.want) > 50 && index%25 != 0 {
					continue
				}
				want, err := engine.GetEventDetailContext(context.Background(), id)
				if err != nil {
					t.Fatalf("GetEventDetailContext(%s) error = %v", id, err)
				}
				if !reflect.DeepEqual(got[id], want) {
					t.Fatalf("detail of %s = %#v, want %#v", id, got[id], want)
				}
			}
		})
	}

	t.Run("canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := engine.GetEventDetailsContext(ctx, stored[:10]); err == nil {
			t.Fatal("GetEventDetailsContext() with a canceled context returned no error")
		}
	})
}

// An ID stored in two rows is one entry, as GetEventDetailContext returns one
// row for it.
func TestGetEventDetailsContextReturnsOneRowPerID(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	base := time.Date(2026, 1, 8, 14, 0, 0, 0, time.UTC)
	for i, id := range []string{"aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb", "bbbbbbbbbbbbbbbb"} {
		if err := writer.Write(timeline.Event{
			EventID: id, ObjectID: fmt.Sprintf("object-%d", i), Ts: base.Add(time.Duration(i) * time.Minute),
			TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file", Title: "t", Entity: "e", RawObject: "{}",
		}); err != nil {
			t.Fatalf("write event %d: %v", i, err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush events: %v", err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	got, err := engine.GetEventDetailsContext(context.Background(), []string{"bbbbbbbbbbbbbbbb", "aaaaaaaaaaaaaaaa"})
	if err != nil {
		t.Fatalf("GetEventDetailsContext() error = %v", err)
	}
	if len(got) != 2 || got["aaaaaaaaaaaaaaaa"].ObjectID != "object-0" ||
		(got["bbbbbbbbbbbbbbbb"].ObjectID != "object-1" && got["bbbbbbbbbbbbbbbb"].ObjectID != "object-2") {
		t.Fatalf("GetEventDetailsContext() = %v", got)
	}
}
