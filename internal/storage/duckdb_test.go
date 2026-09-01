package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestEventRowMarshalsAnnotationProvenanceDetails(t *testing.T) {
	provenance := &AnnotationProvenance{
		RunID:        "run-score-shadow",
		ScenarioID:   "score-shadow-correlation",
		SeedEventID:  "seed-60",
		Relationship: "same web-shell path",
	}
	row := EventRow{
		EventID: "event-0",
		Tags:    []string{"correlated"},
		TagDetails: []Tag{{
			Name:       "correlated",
			Category:   AnnotationCategoryAgent,
			Provenance: provenance,
		}},
		Bookmarks: []Bookmark{{
			EventID:    "event-0",
			Label:      "score shadow",
			Category:   AnnotationCategoryAgent,
			Provenance: provenance,
		}},
	}

	encoded, err := json.Marshal(row)
	if err != nil {
		t.Fatalf("json.Marshal(EventRow) error = %v", err)
	}
	var response struct {
		TagDetails []Tag      `json:"tag_details"`
		Bookmarks  []Bookmark `json:"bookmarks"`
	}
	if err := json.Unmarshal(encoded, &response); err != nil {
		t.Fatalf("json.Unmarshal(EventRow) error = %v", err)
	}
	if len(response.TagDetails) != 1 || response.TagDetails[0].Provenance == nil || response.TagDetails[0].Provenance.RunID != provenance.RunID {
		t.Fatalf("tag details = %#v, want run provenance", response.TagDetails)
	}
	if len(response.Bookmarks) != 1 || response.Bookmarks[0].Provenance == nil || response.Bookmarks[0].Provenance.SeedEventID != provenance.SeedEventID {
		t.Fatalf("bookmarks = %#v, want seed provenance", response.Bookmarks)
	}
}

func TestCanonicalEntityUsesEventlogReasons(t *testing.T) {
	got := canonicalEntity(
		"HOST-1",
		"eventlog entry",
		`{"type":"eventlog entry","entry":{"Computer":"HOST-1"}}`,
		`[{"summary":"Sigma rule Suspicious Process","signature":{"score":70},"matched":[{"data":"cmd.exe","field":"/entry/NewProcessName"}]}]`,
	)
	want := "Sigma rule Suspicious Process · cmd.exe"
	if got != want {
		t.Fatalf("canonicalEntity() = %q, want %q", got, want)
	}
}

func TestCanonicalEntityUsesRegistryValueMatches(t *testing.T) {
	got := canonicalEntity(
		`HKCU\Software\Run\Updater`,
		"registry value",
		`{"type":"registry value","key":"HKCU\\Software\\Run\\Updater","value":"powershell.exe -enc AAAA"}`,
		`[{"summary":"Suspicious Registry Value","signature":{"score":70},"matched":[{"data":"powershell.exe","field":"/value"}]}]`,
	)
	want := `HKCU\Software\Run\Updater · powershell.exe`
	if got != want {
		t.Fatalf("canonicalEntity() = %q, want %q", got, want)
	}
}

func TestGetEventDetailPreservesStoredEntityBeforeCanonicalDisplay(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	event := timeline.Event{
		EventID: "stored-entity", ObjectID: "stored-entity-object",
		Ts: time.Date(2026, 8, 23, 3, 0, 0, 0, time.UTC), TsPrecision: "second",
		TimeKind: "LOG_TIME", TimeBasis: timeline.TimeBasisOccurrence,
		ObjectType: "eventlog entry", Title: "Suspicious Process", Entity: "HOST-1",
		RawObject:  `{"type":"eventlog entry","entry":{"Computer":"HOST-1"}}`,
		RawReasons: `[{"summary":"Sigma rule Suspicious Process","signature":{"score":70},"matched":[{"data":"cmd.exe","field":"/entry/NewProcessName"}]}]`,
		Score:      70,
	}
	if err := writer.Write(event); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	detail, err := engine.GetEventDetail(event.EventID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.StoredEntity != "HOST-1" {
		t.Fatalf("stored entity = %q, want HOST-1", detail.StoredEntity)
	}
	if detail.Entity != "Sigma rule Suspicious Process · cmd.exe" {
		t.Fatalf("canonical display entity = %q", detail.Entity)
	}
	encoded, err := json.Marshal(detail)
	if err != nil {
		t.Fatal(err)
	}
	var public map[string]interface{}
	if err := json.Unmarshal(encoded, &public); err != nil {
		t.Fatal(err)
	}
	if _, exposed := public["stored_entity"]; exposed {
		t.Fatalf("stored entity leaked into public event JSON: %s", encoded)
	}
}

func TestSearchTreatsLikeMetaCharactersLiterally(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	writer, err := NewParquetWriter(eventsDir)
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	base := time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC)
	for _, evt := range []timeline.Event{
		{
			EventID:     "event-underscore",
			ObjectID:    "object-underscore",
			Ts:          base,
			TsPrecision: "second",
			TimeKind:    "MODIFIED",
			ObjectType:  "file",
			Title:       "evil_1.exe",
			Entity:      `C:\Temp\evil_1.exe`,
			RawObject:   `{"path":"C:\\Temp\\evil_1.exe"}`,
			Score:       50,
		},
		{
			EventID:     "event-letter",
			ObjectID:    "object-letter",
			Ts:          base.Add(time.Second),
			TsPrecision: "second",
			TimeKind:    "MODIFIED",
			ObjectType:  "file",
			Title:       "evilX1.exe",
			Entity:      `C:\Temp\evilX1.exe`,
			RawObject:   `{"path":"C:\\Temp\\evilX1.exe"}`,
			Score:       50,
		},
		{
			EventID:     "event-pipe",
			ObjectID:    "object-pipe",
			Ts:          base.Add(2 * time.Second),
			TsPrecision: "second",
			TimeKind:    "MODIFIED",
			ObjectType:  "named pipe",
			Title:       "literal named|pipe artifact",
			Entity:      `\\.\pipe\literal`,
			RawObject:   `{"name":"named|pipe"}`,
			Score:       10,
		},
	} {
		if err := writer.Write(evt); err != nil {
			t.Fatalf("write event: %v", err)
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

	result, err := engine.GetEvents(EventsFilter{Search: "evil_1.exe", Limit: 10})
	if err != nil {
		t.Fatalf("GetEvents() error = %v", err)
	}
	if len(result.Events) != 1 {
		t.Fatalf("GetEvents() returned %d events, want literal underscore match only", len(result.Events))
	}
	if result.Events[0].EventID != "event-underscore" {
		t.Fatalf("matched event = %q, want event-underscore", result.Events[0].EventID)
	}

	byObjectID, err := engine.GetEvents(EventsFilter{Search: "object-underscore", Limit: 10})
	if err != nil {
		t.Fatalf("GetEvents(object ID) error = %v", err)
	}
	if len(byObjectID.Events) != 1 || byObjectID.Events[0].EventID != "event-underscore" {
		t.Fatalf("object ID search events = %#v, want event-underscore", byObjectID.Events)
	}

	byLiteralPipe, err := engine.GetEvents(EventsFilter{Search: "named|pipe", Limit: 10})
	if err != nil {
		t.Fatalf("GetEvents(literal pipe) error = %v", err)
	}
	if len(byLiteralPipe.Events) != 1 || byLiteralPipe.Events[0].EventID != "event-pipe" {
		t.Fatalf("literal pipe search events = %#v, want event-pipe", byLiteralPipe.Events)
	}
}

func TestGetEventsScoreSortIncludesUnscoredEvidenceAtLowEnd(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	base := time.Date(2026, 1, 8, 14, 0, 0, 0, time.UTC)
	for i, score := range []int{0, 10, 20} {
		eventID := fmt.Sprintf("score-%02d", score)
		if err := writer.Write(timeline.Event{
			EventID:     eventID,
			ObjectID:    "object-" + eventID,
			Ts:          base.Add(time.Duration(i) * time.Minute),
			TsPrecision: "second",
			TimeKind:    "MODIFIED",
			ObjectType:  "file",
			Title:       eventID,
			Entity:      eventID,
			Score:       score,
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

	for _, test := range []struct {
		name       string
		descending bool
		want       []float64
	}{
		{name: "lowest scored first", want: []float64{0, 10, 20}},
		{name: "highest scored first", descending: true, want: []float64{20, 10, 0}},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := engine.GetEvents(EventsFilter{
				SortBy:         "score",
				SortDescending: test.descending,
				Limit:          10,
			})
			if err != nil {
				t.Fatalf("GetEvents() error = %v", err)
			}
			if len(result.Events) != len(test.want) {
				t.Fatalf("events = %d, want %d", len(result.Events), len(test.want))
			}
			for i, wantScore := range test.want {
				if result.Events[i].Score != wantScore {
					t.Fatalf("event %d score = %.0f, want %.0f", i, result.Events[i].Score, wantScore)
				}
			}
		})
	}
}

func TestGetEventsScoreSortUsesTimestampDirectionForEqualScores(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	base := time.Date(2026, 1, 8, 14, 0, 0, 0, time.UTC)
	for index, eventID := range []string{"older", "newer"} {
		if err := writer.Write(timeline.Event{
			EventID:     eventID,
			ObjectID:    "object-" + eventID,
			Ts:          base.Add(time.Duration(index) * time.Hour),
			TsPrecision: "second",
			TimeKind:    "MODIFIED",
			ObjectType:  "file",
			Title:       eventID,
			Entity:      eventID,
			Score:       50,
		}); err != nil {
			t.Fatalf("write %s: %v", eventID, err)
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

	for _, test := range []struct {
		name       string
		descending bool
		want       []string
	}{
		{name: "ascending score tie", want: []string{"older", "newer"}},
		{name: "descending score tie", descending: true, want: []string{"newer", "older"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := engine.GetEvents(EventsFilter{
				SortBy:         "score",
				SortDescending: test.descending,
				Limit:          10,
			})
			if err != nil {
				t.Fatalf("GetEvents() error = %v", err)
			}
			if len(result.Events) != len(test.want) {
				t.Fatalf("events = %d, want %d", len(result.Events), len(test.want))
			}
			for index, wantID := range test.want {
				if result.Events[index].EventID != wantID {
					t.Fatalf("event %d = %q, want %q", index, result.Events[index].EventID, wantID)
				}
			}
		})
	}
}

func TestGetEventsDiscoverySortDiversifiesHostsAndPrefersMutationTimesBeforeLimit(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	base := time.Date(2026, 1, 8, 14, 0, 0, 0, time.UTC)
	for index, fixture := range []struct {
		id       string
		hostname string
		score    int
	}{
		{id: "host-a-100", hostname: "HOST-A", score: 100},
		{id: "host-a-99", hostname: "host-a", score: 99},
		{id: "host-a-98", hostname: "HOST-A", score: 98},
		{id: "host-b-10", hostname: "HOST-B", score: 10},
		{id: "host-c-5", hostname: "HOST-C", score: 5},
	} {
		if err := writer.Write(timeline.Event{
			EventID: fixture.id, ObjectID: fixture.id,
			Ts: base.Add(time.Duration(index) * time.Minute), TsPrecision: "second",
			TimeKind: "MODIFIED", ObjectType: "Windows service",
			Title: fixture.id, Entity: fixture.id, Hostname: fixture.hostname, Score: fixture.score,
		}); err != nil {
			t.Fatalf("write %s: %v", fixture.id, err)
		}
	}
	for _, fixture := range []struct {
		id       string
		timeKind string
		ts       time.Time
	}{
		{id: "accessed-newer", timeKind: "ACCESSED", ts: base.Add(30 * 24 * time.Hour)},
		{id: "modified-older", timeKind: "MODIFIED", ts: base},
	} {
		if err := writer.Write(timeline.Event{
			EventID: fixture.id, ObjectID: "same-persistence-file",
			Ts: fixture.ts, TsPrecision: "second", TimeKind: fixture.timeKind,
			ObjectType: "file", Title: fixture.id, Entity: "/etc/systemd/system/example.service",
			Hostname: "HOST-A", Score: 50,
		}); err != nil {
			t.Fatalf("write %s: %v", fixture.id, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close events: %v", err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	diverse, err := engine.GetEvents(EventsFilter{
		ObjectType: "Windows service", SortBy: "discovery", SortDescending: true, Limit: 3,
	})
	if err != nil {
		t.Fatalf("GetEvents(discovery host diversity) error = %v", err)
	}
	wantHosts := []string{"HOST-A", "HOST-B", "HOST-C"}
	if len(diverse.Events) != len(wantHosts) {
		t.Fatalf("host-diverse events = %d, want %d", len(diverse.Events), len(wantHosts))
	}
	for index, wantHost := range wantHosts {
		if diverse.Events[index].Hostname != wantHost {
			t.Fatalf("discovery host %d = %q, want %q (events %#v)", index, diverse.Events[index].Hostname, wantHost, diverse.Events)
		}
	}
	full, err := engine.GetEvents(EventsFilter{
		ObjectType: "Windows service", SortBy: "discovery", SortDescending: true, Limit: 5,
	})
	if err != nil {
		t.Fatalf("GetEvents(discovery full order) error = %v", err)
	}
	var pagedIDs []string
	for offset := 0; offset < 5; offset += 2 {
		page, pageErr := engine.GetEvents(EventsFilter{
			ObjectType: "Windows service", SortBy: "discovery", SortDescending: true,
			Limit: 2, Offset: offset,
		})
		if pageErr != nil {
			t.Fatalf("GetEvents(discovery page at %d) error = %v", offset, pageErr)
		}
		for _, event := range page.Events {
			pagedIDs = append(pagedIDs, event.EventID)
		}
	}
	if len(full.Events) != len(pagedIDs) {
		t.Fatalf("paged discovery events = %d, want %d", len(pagedIDs), len(full.Events))
	}
	for index := range full.Events {
		if pagedIDs[index] != full.Events[index].EventID {
			t.Fatalf("paged discovery order = %#v, want full order %#v", pagedIDs, full.Events)
		}
	}
	if full.Total != 5 {
		t.Fatalf("discovery total = %d, want 5 despite bounded pages", full.Total)
	}

	mutation, err := engine.GetEvents(EventsFilter{
		ObjectType: "file", SortBy: "discovery", SortDescending: true, Limit: 1,
	})
	if err != nil {
		t.Fatalf("GetEvents(discovery time kind) error = %v", err)
	}
	if len(mutation.Events) != 1 || mutation.Events[0].EventID != "modified-older" {
		t.Fatalf("discovery time-kind result = %#v, want modified-older before newer ACCESS row", mutation.Events)
	}
}

func TestGetEventsCanKeepNonChronologicalTimestampsLast(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	events := []timeline.Event{
		{
			EventID: "invalid-zero", ObjectID: "object-invalid-zero",
			Ts: time.Time{}, TsPrecision: "second", TimeKind: "CREATED",
			ObjectType: "file", Title: "invalid-zero", Entity: "invalid-zero",
		},
		{
			EventID: "oldest", ObjectID: "object-oldest",
			Ts: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), TsPrecision: "second", TimeKind: "CREATED",
			ObjectType: "file", Title: "oldest", Entity: "oldest",
		},
		{
			EventID: "newest", ObjectID: "object-newest",
			Ts: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), TsPrecision: "second", TimeKind: "CREATED",
			ObjectType: "file", Title: "newest", Entity: "newest",
		},
		{
			EventID: "untimed", ObjectID: "object-untimed",
			Ts: timeline.UntimedTimestamp(), TsPrecision: timeline.UntimedTsPrecision, TimeKind: timeline.UntimedTimeKind,
			ObjectType: "file", Title: "untimed", Entity: "untimed",
		},
	}
	for _, event := range events {
		if err := writer.Write(event); err != nil {
			t.Fatalf("write %s: %v", event.EventID, err)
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
	invalid, err := engine.GetEventDetail("invalid-zero")
	if err != nil {
		t.Fatalf("GetEventDetail(invalid-zero) error = %v", err)
	}
	if invalid.TimeKind != InvalidOutOfRangeTimeKind || invalid.TsPrecision != timeline.UntimedTsPrecision ||
		invalid.TimeBasis != timeline.TimeBasisNone || !invalid.Ts.Equal(parquetNanosecondSentinel) {
		t.Fatalf("normalized invalid timestamp semantics = %#v", invalid)
	}

	for _, test := range []struct {
		name       string
		descending bool
		want       []string
	}{
		{name: "oldest first", want: []string{"oldest", "newest", "invalid-zero", "untimed"}},
		{name: "newest first", descending: true, want: []string{"newest", "oldest", "untimed", "invalid-zero"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := engine.GetEvents(EventsFilter{
				SortBy:               "timestamp",
				SortDescending:       test.descending,
				NonChronologicalLast: true,
				Limit:                10,
			})
			if err != nil {
				t.Fatalf("GetEvents() error = %v", err)
			}
			if len(result.Events) != len(test.want) {
				t.Fatalf("events = %d, want %d", len(result.Events), len(test.want))
			}
			for index, wantID := range test.want {
				if result.Events[index].EventID != wantID {
					t.Fatalf("event %d = %q, want %q", index, result.Events[index].EventID, wantID)
				}
			}
		})
	}
}

func TestGetEventsCentersTimestampAnchor(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	base := time.Date(2026, 1, 8, 14, 0, 0, 0, time.UTC)
	for i := 0; i < 12; i++ {
		eventID := fmt.Sprintf("event-%02d", i)
		if err := writer.Write(timeline.Event{
			EventID:     eventID,
			ObjectID:    "object-" + eventID,
			Ts:          base.Add(time.Duration(i) * time.Minute),
			TsPrecision: "second",
			TimeKind:    "MODIFIED",
			ObjectType:  "file",
			Title:       eventID,
			Entity:      eventID,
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

	result, err := engine.GetEvents(EventsFilter{
		Limit:           5,
		AnchorEventID:   "event-08",
		AnchorTimestamp: base.Add(8 * time.Minute),
	})
	if err != nil {
		t.Fatalf("GetEvents() error = %v", err)
	}
	if result.Offset != 6 {
		t.Fatalf("Offset = %d, want 6", result.Offset)
	}
	if len(result.Events) != 5 {
		t.Fatalf("events = %d, want 5", len(result.Events))
	}
	if result.Events[2].EventID != "event-08" {
		t.Fatalf("center event = %q, want event-08", result.Events[2].EventID)
	}
	if !result.HasMore {
		t.Fatal("HasMore = false, want true")
	}

	endResult, err := engine.GetEvents(EventsFilter{
		Limit:           5,
		AnchorEventID:   "event-11",
		AnchorTimestamp: base.Add(11 * time.Minute),
	})
	if err != nil {
		t.Fatalf("GetEvents() at end error = %v", err)
	}
	if endResult.Offset != 7 {
		t.Fatalf("end Offset = %d, want 7", endResult.Offset)
	}
	if endResult.Events[4].EventID != "event-11" {
		t.Fatalf("last event = %q, want event-11", endResult.Events[4].EventID)
	}
	if endResult.HasMore {
		t.Fatal("end HasMore = true, want false")
	}
}

func TestGetEventsAnchorUsesEventIDTieBreak(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	timestamp := time.Date(2026, 1, 8, 14, 0, 0, 0, time.UTC)
	for i := 0; i < 7; i++ {
		eventID := fmt.Sprintf("same-time-%02d", i)
		if err := writer.Write(timeline.Event{
			EventID:     eventID,
			ObjectID:    "object-" + eventID,
			Ts:          timestamp,
			TsPrecision: "second",
			TimeKind:    "MODIFIED",
			ObjectType:  "file",
			Title:       eventID,
			Entity:      eventID,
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

	result, err := engine.GetEvents(EventsFilter{
		Limit:           3,
		AnchorEventID:   "same-time-04",
		AnchorTimestamp: timestamp,
	})
	if err != nil {
		t.Fatalf("GetEvents() error = %v", err)
	}
	if result.Offset != 3 {
		t.Fatalf("Offset = %d, want 3", result.Offset)
	}
	if result.Events[1].EventID != "same-time-04" {
		t.Fatalf("center event = %q, want same-time-04", result.Events[1].EventID)
	}
}

func TestGetEventsUsesImportedCanonicalEntities(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	writer, err := NewParquetWriter(eventsDir)
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	base := time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC)
	events := []timeline.Event{
		{
			EventID:     "env-event",
			ObjectID:    "env-object",
			Ts:          base,
			TsPrecision: "second",
			TimeKind:    "TIMESTAMP",
			ObjectType:  "environment variable",
			Title:       "env",
			Entity:      `TEMP=C:\Temp`,
			RawObject:   `{"type":"environment variable","variable":"TEMP","value":"C:\\Temp"}`,
		},
		{
			EventID:     "handle-event",
			ObjectID:    "handle-object",
			Ts:          base.Add(time.Second),
			TsPrecision: "second",
			TimeKind:    "TIMESTAMP",
			ObjectType:  "process handle",
			Title:       "handle: Key",
			Entity:      `\REGISTRY\MACHINE\SOFTWARE`,
			RawObject:   `{"type":"process handle","name":"\\REGISTRY\\MACHINE\\SOFTWARE","handle":364,"handle_type":"Key"}`,
			RawRecord:   `{"id":"handle-object","object":{"type":"process handle"}}`,
		},
		{
			EventID:     "connection-event",
			ObjectID:    "connection-object",
			Ts:          base.Add(2 * time.Second),
			TsPrecision: "second",
			TimeKind:    "TIMESTAMP",
			ObjectType:  "process connection",
			Title:       "connection",
			Entity:      "0.0.0.0:49665",
			RawObject:   `{"type":"process connection","ip":"0.0.0.0","port":49665,"remote_ip":"0.0.0.0","status":"LISTEN"}`,
		},
	}
	for _, event := range events {
		if err := writer.Write(event); err != nil {
			t.Fatalf("write event: %v", err)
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

	result, err := engine.GetEvents(EventsFilter{Limit: 10})
	if err != nil {
		t.Fatalf("GetEvents() error = %v", err)
	}
	if len(result.Events) != len(events) {
		t.Fatalf("GetEvents() returned %d events, want %d", len(result.Events), len(events))
	}

	wantEntities := map[string]string{
		"env-event":        `TEMP=C:\Temp`,
		"handle-event":     `\REGISTRY\MACHINE\SOFTWARE`,
		"connection-event": "0.0.0.0:49665",
	}
	for _, event := range result.Events {
		if event.Entity != wantEntities[event.EventID] {
			t.Errorf("event %q Entity = %q, want %q", event.EventID, event.Entity, wantEntities[event.EventID])
		}
		if event.RawObject != "" {
			t.Errorf("summary event %q exposed raw object", event.EventID)
		}
	}

	detail, err := engine.GetEventDetail("handle-event")
	if err != nil {
		t.Fatalf("GetEventDetail() error = %v", err)
	}
	if detail.Entity != wantEntities["handle-event"] {
		t.Fatalf("detail Entity = %q, want %q", detail.Entity, wantEntities["handle-event"])
	}
	if detail.RawObject == "" {
		t.Fatal("detail did not include raw object")
	}
	if detail.RawRecord != events[1].RawRecord {
		t.Fatalf("detail RawRecord = %q, want %q", detail.RawRecord, events[1].RawRecord)
	}
}

func TestGetEventsAroundTimeBalancesDenseWindow(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	writer, err := NewParquetWriter(eventsDir)
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	center := time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC)
	writeEvent := func(eventID string, ts time.Time) {
		t.Helper()
		evt := timeline.Event{
			EventID:     eventID,
			ObjectID:    "object-" + eventID,
			Ts:          ts,
			TsPrecision: "second",
			TimeKind:    "MODIFIED",
			ObjectType:  "file",
			Title:       eventID,
			Entity:      `C:\Temp\` + eventID,
			RawObject:   fmt.Sprintf(`{"path":"C:\\Temp\\%s"}`, eventID),
		}
		if err := writer.Write(evt); err != nil {
			t.Fatalf("write %s: %v", eventID, err)
		}
	}

	for secondsAway := 1; secondsAway <= 12; secondsAway++ {
		writeEvent(fmt.Sprintf("before-%02d", secondsAway), center.Add(-time.Duration(secondsAway)*time.Second))
	}
	writeEvent("pivot", center)
	for secondsAway := 1; secondsAway <= 4; secondsAway++ {
		writeEvent(fmt.Sprintf("after-%02d", secondsAway), center.Add(time.Duration(secondsAway)*time.Second))
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("flush events: %v", err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	result, err := engine.GetEventsAroundTime(
		center,
		center.Add(-time.Minute),
		center.Add(time.Minute),
		"pivot",
		5,
	)
	if err != nil {
		t.Fatalf("GetEventsAroundTime() error = %v", err)
	}
	if result.Total != 17 || !result.HasMore {
		t.Fatalf("metadata = total %d, has_more %v; want 17, true", result.Total, result.HasMore)
	}

	wantIDs := []string{"before-02", "before-01", "pivot", "after-01", "after-02"}
	if len(result.Events) != len(wantIDs) {
		t.Fatalf("GetEventsAroundTime() returned %d events, want %d", len(result.Events), len(wantIDs))
	}
	for i, wantID := range wantIDs {
		if result.Events[i].EventID != wantID {
			t.Errorf("event[%d] = %q, want %q; events = %#v", i, result.Events[i].EventID, wantID, result.Events)
		}
		if i > 0 && result.Events[i].Ts.Before(result.Events[i-1].Ts) {
			t.Errorf("events are not chronological: %s precedes %s", result.Events[i].EventID, result.Events[i-1].EventID)
		}
	}
}

func TestGetEventsAroundTimeInScanExcludesOtherCompositeIdentities(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	center := time.Date(2026, 8, 23, 9, 0, 0, 0, time.UTC)
	for _, event := range []timeline.Event{
		{EventID: "local-before", ObjectID: "local-before", Ts: center.Add(-time.Second), TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file", Hostname: "HOST-A", ScanID: "scan-a"},
		{EventID: "pivot", ObjectID: "pivot", Ts: center, TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file", Hostname: "HOST-A", ScanID: "scan-a"},
		{EventID: "local-after", ObjectID: "local-after", Ts: center.Add(time.Second), TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file", Hostname: "HOST-A", ScanID: "scan-a"},
		{EventID: "other-host", ObjectID: "other-host", Ts: center.Add(time.Nanosecond), TsPrecision: "nanosecond", TimeKind: "MODIFIED", ObjectType: "file", Hostname: "HOST-B", ScanID: "scan-a"},
		{EventID: "other-scan", ObjectID: "other-scan", Ts: center.Add(2 * time.Nanosecond), TsPrecision: "nanosecond", TimeKind: "MODIFIED", ObjectType: "file", Hostname: "HOST-A", ScanID: "scan-b"},
	} {
		if err := writer.Write(event); err != nil {
			t.Fatalf("write %s: %v", event.EventID, err)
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
	result, err := engine.GetEventsAroundTimeInScan(
		context.Background(), center, center.Add(-time.Minute), center.Add(time.Minute), "pivot", 10,
		ScanIdentity{Hostname: "host-a", ScanID: "scan-a"},
	)
	if err != nil {
		t.Fatalf("GetEventsAroundTimeInScan() error = %v", err)
	}
	if result.Total != 3 || result.HasMore || len(result.Events) != 3 {
		t.Fatalf("scoped result = %#v, want three local events", result)
	}
	for _, event := range result.Events {
		if event.Hostname != "HOST-A" || event.ScanID != "scan-a" {
			t.Fatalf("out-of-scope event = %#v", event)
		}
	}
}

func TestGetEventsAroundTimeTimestampOnlyPrefersExactCenter(t *testing.T) {
	center := time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC)
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	for _, event := range []timeline.Event{
		{EventID: "before", ObjectID: "before", Ts: center.Add(-time.Second), TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file"},
		{EventID: "exact", ObjectID: "exact", Ts: center, TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file"},
		{EventID: "after", ObjectID: "after", Ts: center.Add(time.Second), TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file"},
	} {
		if err := writer.Write(event); err != nil {
			t.Fatalf("write event: %v", err)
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

	offsetCenter := center.In(time.FixedZone("UTC+2", 2*60*60))
	result, err := engine.GetEventsAroundTime(offsetCenter, offsetCenter.Add(-time.Minute), offsetCenter.Add(time.Minute), "", 1)
	if err != nil {
		t.Fatalf("GetEventsAroundTime() error = %v", err)
	}
	if len(result.Events) != 1 || result.Events[0].EventID != "exact" {
		t.Fatalf("events = %#v, want exact-center event", result.Events)
	}
}

func TestUntimedEventsAreSearchableButExcludedFromBuckets(t *testing.T) {
	caseDir := t.TempDir()
	eventsDir := filepath.Join(caseDir, "events")
	writer, err := NewParquetWriter(eventsDir)
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}

	timedTs := time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC)
	events := []timeline.Event{
		{
			EventID:     "timed-event",
			ObjectID:    "timed-object",
			Ts:          timedTs,
			TsPrecision: "second",
			TimeKind:    "MODIFIED",
			ObjectType:  "file",
			Title:       "timed.exe",
			Entity:      `C:\Temp\timed.exe`,
			RawObject:   `{"path":"C:\\Temp\\timed.exe"}`,
			Score:       10,
		},
		{
			EventID:     "untimed-event",
			ObjectID:    "untimed-object",
			Ts:          timeline.UntimedTimestamp(),
			TsPrecision: timeline.UntimedTsPrecision,
			TimeKind:    timeline.UntimedTimeKind,
			ObjectType:  "named pipe",
			Title:       "pipe",
			Entity:      `\\.\pipe\evil`,
			RawObject:   `{"type":"named pipe","pipe":"\\\\.\\pipe\\evil","marker":"critical-pipe"}`,
			Score:       80,
		},
	}
	for _, evt := range events {
		if err := writer.Write(evt); err != nil {
			t.Fatalf("write event: %v", err)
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

	result, err := engine.GetEvents(EventsFilter{Search: "critical-pipe", Limit: 10})
	if err != nil {
		t.Fatalf("GetEvents() error = %v", err)
	}
	if len(result.Events) != 1 {
		t.Fatalf("GetEvents() returned %d events, want untimed raw_object match", len(result.Events))
	}
	if result.Events[0].EventID != "untimed-event" {
		t.Fatalf("matched event = %q, want untimed-event", result.Events[0].EventID)
	}

	defaultView, err := engine.GetEvents(EventsFilter{
		MinDate:        DefaultMinDate,
		MaxDate:        "2030-01-01T00:00:00Z",
		IncludeUntimed: true,
		Limit:          10,
	})
	if err != nil {
		t.Fatalf("GetEvents() default view error = %v", err)
	}
	if len(defaultView.Events) != 2 {
		t.Fatalf("GetEvents() default view returned %d events, want timed and untimed", len(defaultView.Events))
	}
	defaultCounts, err := engine.GetFilteredCountsWithFilter(EventsFilter{
		MinDate:        DefaultMinDate,
		MaxDate:        "2030-01-01T00:00:00Z",
		IncludeUntimed: true,
	})
	if err != nil {
		t.Fatalf("GetFilteredCountsWithFilter() default view error = %v", err)
	}
	if defaultCounts.ObjectTypes["file"] != 1 || defaultCounts.ObjectTypes["named pipe"] != 1 {
		t.Fatalf("default object type counts = %#v, want timed and untimed", defaultCounts.ObjectTypes)
	}

	explicitRange, err := engine.GetEvents(EventsFilter{
		From:           "1960-01-01T00:00:00Z",
		To:             "1980-01-01T00:00:00Z",
		IncludeUntimed: true,
		Limit:          10,
	})
	if err != nil {
		t.Fatalf("GetEvents() explicit range error = %v", err)
	}
	if len(explicitRange.Events) != 0 {
		t.Fatalf("explicit range returned %#v, want no placeholder untimed event", explicitRange.Events)
	}
	explicitCounts, err := engine.GetFilteredCountsWithFilter(EventsFilter{
		From:           "1960-01-01T00:00:00Z",
		To:             "1980-01-01T00:00:00Z",
		IncludeUntimed: true,
	})
	if err != nil {
		t.Fatalf("GetFilteredCountsWithFilter() explicit range error = %v", err)
	}
	if len(explicitCounts.ObjectTypes) != 0 || len(explicitCounts.TimeKinds) != 0 {
		t.Fatalf("explicit range counts = %#v, want empty", explicitCounts)
	}

	untimedCounts, err := engine.GetFilteredCountsWithFilter(EventsFilter{
		MinDate:        DefaultMinDate,
		IncludeUntimed: true,
		TimeKinds:      []string{timeline.UntimedTimeKind},
		TimeKindMode:   "include",
	})
	if err != nil {
		t.Fatalf("GetFilteredCountsWithFilter() untimed error = %v", err)
	}
	if len(untimedCounts.ObjectTypes) != 1 || untimedCounts.ObjectTypes["named pipe"] != 1 {
		t.Fatalf("untimed object type counts = %#v, want named pipe only", untimedCounts.ObjectTypes)
	}

	hidden, err := engine.GetEvents(EventsFilter{
		Search:  "critical-pipe",
		MinDate: DefaultMinDate,
		Limit:   10,
	})
	if err != nil {
		t.Fatalf("GetEvents() with MinDate error = %v", err)
	}
	if len(hidden.Events) != 0 {
		t.Fatalf("GetEvents() with MinDate returned %d events, want 0", len(hidden.Events))
	}
	if hidden.HiddenByTimeRange != 1 {
		t.Fatalf("HiddenByTimeRange = %d, want 1", hidden.HiddenByTimeRange)
	}

	hiddenWithScore, err := engine.GetEvents(EventsFilter{
		Search:   "critical-pipe",
		MinDate:  DefaultMinDate,
		MinScore: 90,
		Limit:    10,
	})
	if err != nil {
		t.Fatalf("GetEvents() with hidden score filter error = %v", err)
	}
	if hiddenWithScore.HiddenByTimeRange != 0 {
		t.Fatalf("score-filtered HiddenByTimeRange = %d, want 0", hiddenWithScore.HiddenByTimeRange)
	}

	hiddenWithExclusion, err := engine.GetEvents(EventsFilter{
		Search:            "critical-pipe",
		MinDate:           DefaultMinDate,
		ExclusionPatterns: []string{"critical-pipe"},
		Limit:             10,
	})
	if err != nil {
		t.Fatalf("GetEvents() with hidden exclusion filter error = %v", err)
	}
	if hiddenWithExclusion.HiddenByTimeRange != 0 {
		t.Fatalf("exclusion-filtered HiddenByTimeRange = %d, want 0", hiddenWithExclusion.HiddenByTimeRange)
	}

	buckets, err := engine.GetBucketsByType("", "", "day", "1970-01-01T00:00:00Z")
	if err != nil {
		t.Fatalf("GetBucketsByType() error = %v", err)
	}
	if len(buckets) != 1 {
		t.Fatalf("GetBucketsByType() returned %d buckets, want only timed bucket", len(buckets))
	}
	wantBucket := time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	if buckets[0].Bucket != wantBucket {
		t.Fatalf("bucket = %q, want %q", buckets[0].Bucket, wantBucket)
	}
}

func BenchmarkLargeCaseFilters(b *testing.B) {
	caseDir := os.Getenv("THOR_LENS_BENCH_CASE")
	if caseDir == "" {
		b.Skip("set THOR_LENS_BENCH_CASE to benchmark an imported case")
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		b.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	b.Cleanup(func() {
		_ = engine.Close()
	})

	filter := EventsFilter{
		MinDate:        "2000-01-01T00:00:00Z",
		MaxDate:        "2026-08-05T00:00:00Z",
		IncludeUntimed: true,
		ObjectTypes:    []string{"file"},
		ObjectTypeMode: "include",
		Limit:          100,
	}

	b.Run("events-by-object-type", func(b *testing.B) {
		for b.Loop() {
			if _, err := engine.GetEvents(filter); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("filtered-counts", func(b *testing.B) {
		countFilter := filter
		countFilter.ObjectTypes = nil
		for b.Loop() {
			if _, err := engine.GetFilteredCountsWithFilter(countFilter); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("full-text-search", func(b *testing.B) {
		searchFilter := EventsFilter{
			Search:         "powershell",
			IncludeUntimed: true,
			Limit:          100,
		}
		for b.Loop() {
			if _, err := engine.GetEvents(searchFilter); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("count-histogram", func(b *testing.B) {
		for b.Loop() {
			if _, err := engine.GetBucketsByType(
				"", "", "day", filter.MinDate,
			); err != nil {
				b.Fatal(err)
			}
		}
	})
}
