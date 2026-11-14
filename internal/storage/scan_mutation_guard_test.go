package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestScanEventReferenceStatsUsesCompositeIdentity(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	for index, event := range []timeline.Event{
		{EventID: "host-a-one", ObjectID: "a1", Hostname: "HOST-A", ScanID: "shared", RawObject: `{}`},
		{EventID: "host-a-two", ObjectID: "a2", Hostname: "host-a", ScanID: "shared", RawObject: `{}`},
		{EventID: "host-b", ObjectID: "b", Hostname: "HOST-B", ScanID: "shared", RawObject: `{}`},
	} {
		event.Ts = time.Date(2026, 8, 24, 12, 0, index, 0, time.UTC)
		event.TsPrecision = "second"
		event.TimeKind = "LOG_TIME"
		event.ObjectType = "log line"
		if err := writer.Write(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	stats, err := engine.ScanEventReferenceStatsContext(context.Background(), ScanIdentity{
		Hostname: " host-A ", ScanID: "shared",
	}, "", EventReferences{
		ReferenceComments:     {"host-a-two", "host-b", "host-a-two", "missing"},
		ReferenceAgentResults: {"host-a-two"},
		ReferenceSelections:   {"host-b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Events != 2 || stats.ReferencedEventIDs != 1 {
		t.Fatalf("stats = %#v, want 2 events and 1 referenced event", stats)
	}
	// Each kind counts the scan's events it refers to; a kind that refers to
	// none of them is left out.
	if len(stats.ReferencesByKind) != 2 || stats.ReferencesByKind[ReferenceComments] != 1 ||
		stats.ReferencesByKind[ReferenceAgentResults] != 1 {
		t.Fatalf("references by kind = %#v, want one event each for comments and agent results", stats.ReferencesByKind)
	}
}

// The receiver keys a scan by its identity trimmed with strings.TrimSpace, so
// removing the scan removes events whose identity has other surrounding
// whitespace too, and the guard must count their references.
func TestScanEventReferenceStatsTrimsWhitespaceLikeTheScanKey(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	for index, event := range []timeline.Event{
		{EventID: "plain", ObjectID: "a1", Hostname: "host-a", ScanID: "scan-a", RawObject: `{}`},
		{EventID: "line-separator", ObjectID: "a2", Hostname: "host-a\u2028", ScanID: "\u0085scan-a", RawObject: `{}`},
		{EventID: "inner", ObjectID: "a3", Hostname: "host\u2028-a", ScanID: "scan-a", RawObject: `{}`},
	} {
		event.Ts = time.Date(2026, 8, 24, 12, 0, index, 0, time.UTC)
		event.TsPrecision = "second"
		event.TimeKind = "LOG_TIME"
		event.ObjectType = "log line"
		if err := writer.Write(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	stats, err := engine.ScanEventReferenceStatsContext(context.Background(), ScanIdentity{
		Hostname: "host-a", ScanID: "scan-a",
	}, "", EventReferences{ReferenceComments: {"line-separator", "inner"}})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Events != 2 || stats.ReferencedEventIDs != 1 {
		t.Fatalf("stats = %#v, want 2 events and 1 referenced event", stats)
	}
}

// Removing a received scan removes every event read from its source file,
// including the unparsed records that carry no scan identity, so the guard
// counts the references to those too. Events of other source files are not
// the scan's.
func TestScanEventReferenceStatsCountsUnparsedEventsOfTheSourceFile(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	for index, event := range []timeline.Event{
		{EventID: "parsed", ObjectID: "a1", ObjectType: "log line", Hostname: "host-a", ScanID: "scan-a", SourceFile: "host-a_scan-a.jsonl"},
		{EventID: "unparsed", ObjectID: "a2", ObjectType: "unparsed record", SourceFile: "host-a_scan-a.jsonl"},
		{EventID: "other-file", ObjectID: "b1", ObjectType: "unparsed record", SourceFile: "host-b_scan-b.jsonl"},
	} {
		event.Ts = time.Date(2026, 8, 24, 12, 0, index, 0, time.UTC)
		event.TsPrecision = "second"
		event.TimeKind = "LOG_TIME"
		event.RawObject = `{}`
		if err := writer.Write(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	stats, err := engine.ScanEventReferenceStatsContext(context.Background(), ScanIdentity{
		Hostname: "host-a", ScanID: "scan-a",
	}, "host-a_scan-a.jsonl", EventReferences{ReferenceComments: {"unparsed", "other-file"}})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Events != 2 || stats.ReferencedEventIDs != 1 || stats.ReferencesByKind[ReferenceComments] != 1 {
		t.Fatalf("stats = %#v, want 2 events and the comment on the unparsed one", stats)
	}
}

func TestReferencedEventIDsIncludesAnalystAndAgentState(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	statements := []struct {
		query string
		args  []any
	}{
		{"INSERT INTO tags (event_id, tag) VALUES (?, ?)", []any{"tagged", "review"}},
		{"INSERT INTO comments (event_id, comment) VALUES (?, ?)", []any{"commented", "note"}},
		{"INSERT INTO bookmarks (event_id, label) VALUES (?, ?)", []any{"bookmarked", "pivot"}},
		{"INSERT INTO selections (name) VALUES (?)", []any{"triage"}},
		{"INSERT INTO selection_events (selection_id, event_id) VALUES (1, ?)", []any{"selected"}},
		{"INSERT INTO case_dispositions (event_id, status, reason, note, category) VALUES (?, ?, ?, ?, ?)", []any{"dismissed", "dismissed", "test", "ui", "human"}},
		{`INSERT INTO annotation_provenance
			(annotation_type, event_id, value, run_id, scenario_id, seed_event_id)
			VALUES ('tag', ?, 'x', 'run', 'scenario', ?)`, []any{"agent-child", "agent-seed"}},
	}
	for _, statement := range statements {
		if _, err := store.db.Exec(statement.query, statement.args...); err != nil {
			t.Fatalf("%s: %v", statement.query, err)
		}
	}

	got, err := store.ReferencedEventIDs()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"agent-child", "agent-seed", "bookmarked", "commented", "dismissed", "selected", "tagged"}
	if len(got) != len(want) {
		t.Fatalf("ReferencedEventIDs() = %#v, want %#v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("ReferencedEventIDs() = %#v, want %#v", got, want)
		}
	}
}
