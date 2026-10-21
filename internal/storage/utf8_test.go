package storage

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

const (
	// invalidUTF8Text holds a stray byte and a multi-byte rune cut short, the two
	// shapes of invalid UTF-8 that input lines and byte-wise truncation produce.
	invalidUTF8Text = "a\xffb\xe6\x97"
	repairedUTF8    = "a\uFFFDb\uFFFD"
)

// eventWithInvalidUTF8 returns an event whose string fields all hold
// invalid UTF-8. Reflection keeps the helper complete when Event gains a field.
func eventWithInvalidUTF8(t *testing.T) timeline.Event {
	t.Helper()
	event := timeline.Event{
		Ts: time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC), Score: 7, SourceLine: 3,
	}
	fields := reflect.ValueOf(&event).Elem()
	stringFields := 0
	for i := 0; i < fields.NumField(); i++ {
		if fields.Field(i).Kind() == reflect.String {
			fields.Field(i).SetString(invalidUTF8Text)
			stringFields++
		}
	}
	if stringFields == 0 {
		t.Fatal("timeline.Event has no string fields")
	}
	return event
}

func TestNormalizeEventStringsRepairsEveryStringField(t *testing.T) {
	event := eventWithInvalidUTF8(t)
	if !NormalizeEventStrings(&event) {
		t.Fatal("NormalizeEventStrings() = false, want true for an event with invalid UTF-8")
	}

	fields := reflect.ValueOf(event)
	for i := 0; i < fields.NumField(); i++ {
		if fields.Field(i).Kind() != reflect.String {
			continue
		}
		name := fields.Type().Field(i).Name
		if got := fields.Field(i).String(); got != repairedUTF8 {
			t.Errorf("%s = %q, want %q", name, got, repairedUTF8)
		}
	}
	if event.Score != 7 || event.SourceLine != 3 || !event.Ts.Equal(time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC)) {
		t.Fatalf("non-string fields changed: %#v", event)
	}
}

func TestNormalizeEventStringsLeavesValidTextUntouched(t *testing.T) {
	event := timeline.Event{
		EventID: "event-1", ObjectType: "file", Title: "日本語.exe", Entity: `C:\Users\Jörg\Ünïcode 😀.exe`,
		RawObject: `{"path":"C:\\Temp\\ä.exe"}`, RawRecord: "строка\u00a0записи", Hostname: "HOST-é",
	}
	want := event
	if NormalizeEventStrings(&event) {
		t.Fatal("NormalizeEventStrings() = true for valid UTF-8")
	}
	if event != want {
		t.Fatalf("valid event changed: got %#v, want %#v", event, want)
	}
	if NormalizeEventStrings(nil) {
		t.Fatal("NormalizeEventStrings(nil) = true")
	}
}

func assertEventStringsRepaired(t *testing.T, got *EventRow) {
	t.Helper()
	for name, value := range map[string]string{
		"EventID": got.EventID, "ObjectID": got.ObjectID, "TsPrecision": got.TsPrecision,
		"TimeKind": got.TimeKind, "TimeBasis": got.TimeBasis, "ObjectType": got.ObjectType,
		"Title": got.Title, "Entity": got.StoredEntity, "RawObject": got.RawObject,
		"RawReasons": got.RawReasons, "RawReferences": got.RawReferences, "RawRecord": got.RawRecord,
		"Hostname": got.Hostname, "Level": got.Level, "Module": got.Module, "ScanID": got.ScanID,
		"RecordKind": got.RecordKind, "SourceFile": got.SourceFile,
	} {
		if value != repairedUTF8 {
			t.Errorf("%s = %q, want %q", name, value, repairedUTF8)
		}
	}
}

func TestParquetWriterStoresInvalidUTF8AsReplacementCharacters(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	if err := writer.Write(eventWithInvalidUTF8(t)); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()
	if _, err := engine.GetFilteredCounts("", "", "", ""); err != nil {
		t.Fatalf("GetFilteredCounts() error = %v; the case must stay readable", err)
	}
	detail, err := engine.GetEventDetail(repairedUTF8)
	if err != nil {
		t.Fatalf("GetEventDetail() error = %v", err)
	}
	assertEventStringsRepaired(t, detail)
}

func TestLiveBatchStoresInvalidUTF8AsReplacementCharacters(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	if _, err := WriteLiveBatch(
		eventsDir, filepath.Join(caseDir, ".live", "staging"), "batch-invalid-utf8",
		json.RawMessage(`{"revision":1}`), []timeline.Event{eventWithInvalidUTF8(t)}, nil,
	); err != nil {
		t.Fatalf("WriteLiveBatch() error = %v", err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()
	if _, err := engine.GetFilteredCounts("", "", "", ""); err != nil {
		t.Fatalf("GetFilteredCounts() error = %v; the case must stay readable", err)
	}
	detail, err := engine.GetEventDetail(repairedUTF8)
	if err != nil {
		t.Fatalf("GetEventDetail() error = %v", err)
	}
	assertEventStringsRepaired(t, detail)
}
