package server

import (
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// The filter panel shows the values /api/filtered-counts returns and sends the
// value it shows back as the filter. Selecting a value must therefore list as
// many events as the facet counted for it, and excluding it the rest.

type facetSweepEvent struct {
	objectType, hostname, scanID string
	score                        int
	at                           string // empty for an untimed record
	timeKind, timeBasis          string
	recordKind, title            string
}

// facetSweepEvents are parityEvents and rows whose stored values a facet must
// count and filter alike: object types spelled with other case, spaces or a
// tab, hostnames with blanks around them or made of blanks only, a scan ID
// with blanks, empty time kinds, bases and record roles, untimed records and
// a record before the configured date range.
func facetSweepEvents() []facetSweepEvent {
	events := make([]facetSweepEvent, 0, len(parityEvents)+9)
	for _, event := range parityEvents {
		scanID := ""
		if event.hostname != "" {
			scanID = "scan-" + strings.TrimPrefix(event.hostname, "host-")
		}
		events = append(events, facetSweepEvent{event.objectType, event.hostname, scanID, event.score, event.at,
			event.timeKind, event.timeBasis, event.recordKind, event.title})
	}
	return append(events,
		facetSweepEvent{"file", "host-a", "scan-a", 50, "", timeline.UntimedTimeKind, timeline.TimeBasisNone, "assessment", "untimed-10"},
		facetSweepEvent{"process", "host-b", "scan-b", 0, "", timeline.UntimedTimeKind, timeline.TimeBasisNone, "message", "untimed-11"},
		facetSweepEvent{"service", "host-c", "scan-c", 65, "1999-05-01T00:00:00Z", "CREATED", timeline.TimeBasisArtifact, "assessment", "early-12"},
		facetSweepEvent{"File", "Host-A ", "scan-a", 85, "2026-01-08T09:30:00Z", "MODIFIED", timeline.TimeBasisArtifact, "assessment", "dropper-13"},
		facetSweepEvent{"file", "", "scan-x", 20, "2026-01-08T09:40:00Z", "", "", "", "plain-14"},
		facetSweepEvent{" file", "host-a", " scan-a", 20, "2026-01-08T09:50:00Z", "MODIFIED", timeline.TimeBasisArtifact, "assessment", "plain-15"},
		facetSweepEvent{"process", "\thost-c", "scan-c", 45, "2026-01-09T08:00:00Z", "CREATED", timeline.TimeBasisOccurrence, "assessment", "dropper-16"},
		facetSweepEvent{"service", "  ", "", 10, "2026-01-09T09:00:00Z", "MODIFIED", timeline.TimeBasisArtifact, "message", "plain-17"},
		facetSweepEvent{"\tprocess", "host-b", "scan-b", 70, "2026-01-09T10:00:00Z", "CREATED", timeline.TimeBasisOccurrence, "assessment", "plain-18"},
	)
}

// newFacetSweepHandler imports facetSweepEvents into a case whose meta.json
// lists scan-a of host-a as complete and scan-b of host-b as receiving.
func newFacetSweepHandler(t *testing.T) *APIHandler {
	t.Helper()
	caseDir := t.TempDir()
	writer, err := storage.NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	for index, event := range facetSweepEvents() {
		at, precision := timeline.UntimedTimestamp(), timeline.UntimedTsPrecision
		if event.at != "" {
			if at, err = time.Parse(time.RFC3339, event.at); err != nil {
				t.Fatalf("parse fixture time %q: %v", event.at, err)
			}
			precision = "second"
		}
		reasons := ""
		if event.score > 0 {
			reasons = fmt.Sprintf(`[{"signature":{"score":%d}}]`, event.score)
		}
		id := fmt.Sprintf("%016x", index+1)
		if err := writer.Write(timeline.Event{
			EventID: id, ObjectID: id, Ts: at, TsPrecision: precision,
			TimeKind: event.timeKind, TimeBasis: event.timeBasis, ObjectType: event.objectType,
			Title: event.title, Entity: event.title, RawObject: `{}`, RawReasons: reasons,
			RecordKind: event.recordKind, Score: event.score, Hostname: event.hostname, ScanID: event.scanID,
		}); err != nil {
			t.Fatalf("Write(%s) error = %v", id, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	meta := &timeline.CaseMeta{CaseName: "facet-sweep", Ingestion: &timeline.IngestionMeta{
		Lifecycle: "open",
		Scans: []timeline.IngestionScanMeta{
			{ScanEvidence: timeline.ScanEvidence{Hostname: "host-a", ScanID: "scan-a", FinishObserved: true}},
			{ScanEvidence: timeline.ScanEvidence{Hostname: "host-b", ScanID: "scan-b"}},
		},
	}}
	if err := meta.Save(caseDir); err != nil {
		t.Fatalf("save meta: %v", err)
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

func eventsTotal(t *testing.T, handler *APIHandler, query string) int64 {
	t.Helper()
	var list struct {
		Total int64 `json:"total"`
	}
	getJSON(t, handler.HandleEvents, "/api/events?limit=1&"+query, &list)
	return list.Total
}

func TestEveryFacetValueFiltersToItsCount(t *testing.T) {
	handler := newFacetSweepHandler(t)
	for _, base := range []string{
		"",
		"include_untimed=true",
		"min_date=2000-01-01T00:00:00Z",
		"min_date=2000-01-01T00:00:00Z&include_untimed=true",
		"from=2026-01-07T00:00:00Z",
		"from=2026-01-07T00:00:00Z&include_untimed=true",
		"min_score=40",
		"q=dropper&include_untimed=true",
	} {
		t.Run("base "+base, func(t *testing.T) {
			total := eventsTotal(t, handler, base)
			var counts storage.FilteredCountsResult
			getJSON(t, handler.HandleFilteredCounts, "/api/filtered-counts?"+base, &counts)
			for _, facet := range []struct {
				param, modeParam string
				counts           map[string]int64
			}{
				{"object_types", "object_type_mode", counts.ObjectTypes},
				{"time_kinds", "time_kind_mode", counts.TimeKinds},
				{"time_bases", "time_basis_mode", counts.TimeBases},
				{"record_kinds", "record_kind_mode", counts.RecordKinds},
				{"hostnames", "", counts.Hostnames},
				{"scan_states", "scan_state_mode", counts.ScanStates},
			} {
				t.Run(facet.param, func(t *testing.T) {
					var sum int64
					for _, value := range slices.Sorted(maps.Keys(facet.counts)) {
						count := facet.counts[value]
						sum += count
						selected := facet.param + "=" + url.QueryEscape(value)
						if base != "" {
							selected = base + "&" + selected
						}
						if got := eventsTotal(t, handler, selected); got != count {
							t.Errorf("%q: facet counts %d, filtering by it lists %d", value, count, got)
						}
						if facet.modeParam == "" {
							continue
						}
						if got := eventsTotal(t, handler, selected+"&"+facet.modeParam+"=exclude"); got != total-count {
							t.Errorf("%q: facet counts %d of %d, excluding it lists %d, want %d", value, count, total, got, total-count)
						}
					}
					if sum != total {
						t.Errorf("facet adds up to %d, the list has %d events", sum, total)
					}
				})
			}
		})
	}
}

// The object type facet counts a type as the filter matches it, ignoring case
// and the blanks around it, and names it by its most common spelling: "file"
// stands for six "file", one "File" and one " file", "process" for four
// "process" and one "\tprocess".
func TestObjectTypeFacetNamesATypeByItsMostCommonSpelling(t *testing.T) {
	handler := newFacetSweepHandler(t)
	var counts storage.FilteredCountsResult
	getJSON(t, handler.HandleFilteredCounts, "/api/filtered-counts", &counts)
	want := map[string]int64{"file": 8, "process": 5, "registry key": 2, "service": 4}
	if !maps.Equal(counts.ObjectTypes, want) {
		t.Errorf("object types = %v, want %v", counts.ObjectTypes, want)
	}
}
