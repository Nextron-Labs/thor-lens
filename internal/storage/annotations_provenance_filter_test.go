package storage

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

// provenanceKey names a record by the fields the filters select on.
func provenanceKey(record AnnotationProvenanceRecord) string {
	return record.Provenance.RunID + " " + record.AnnotationType + " " + record.EventID + " " + record.Value
}

func provenanceKeys(records []AnnotationProvenanceRecord) []string {
	keys := make([]string, 0, len(records))
	for _, record := range records {
		keys = append(keys, provenanceKey(record))
	}
	return keys
}

func TestGetAnnotationProvenanceFiltersMatchEachFieldExactly(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	runA := AnnotationProvenance{RunID: "run-A", ScenarioID: "triage", SeedEventID: "seed-1"}
	runB := AnnotationProvenance{RunID: "run-B", ScenarioID: "persistence", SeedEventID: "seed-2"}
	runC := AnnotationProvenance{RunID: "run-C", ScenarioID: "triage", SeedEventID: "seed-2"}
	// Human annotations have no provenance records and never show up below.
	mustAnnotate(t, "AddTag(human)", store.AddTag("event-1", "reviewed", AnnotationCategoryHuman))
	mustAnnotate(t, "AddTagWithProvenance(A)", store.AddTagWithProvenance("event-1", "suspicious", runA))
	mustAnnotate(t, "AddCommentWithProvenance(A)", store.AddCommentWithProvenance("event-1", "A note", runA))
	mustAnnotate(t, "SetBookmarkWithProvenance(A)", store.SetBookmarkWithProvenance("event-2", "A label", runA))
	mustAnnotate(t, "AddTagWithProvenance(B)", store.AddTagWithProvenance("event-1", "suspicious", runB))
	mustAnnotate(t, "AddTagWithProvenance(B)", store.AddTagWithProvenance("event-2", "persistence", runB))
	mustAnnotate(t, "AddCommentWithProvenance(B)", store.AddCommentWithProvenance("event-2", "B note", runB))
	mustAnnotate(t, "SetBookmarkWithProvenance(C)", store.SetBookmarkWithProvenance("event-1", "C label", runC))
	mustAnnotate(t, "AddComment(human)", store.AddComment("event-1", "analyst note"))
	mustAnnotate(t, "SetBookmark(human)", store.SetBookmark("event-2", "analyst label"))

	const (
		aTag      = "run-A tag event-1 suspicious"
		aComment  = "run-A comment event-1 A note"
		aBookmark = "run-A bookmark event-2 A label"
		bTag1     = "run-B tag event-1 suspicious"
		bTag2     = "run-B tag event-2 persistence"
		bComment  = "run-B comment event-2 B note"
		cBookmark = "run-C bookmark event-1 C label"
	)
	tests := []struct {
		name   string
		filter AnnotationProvenanceFilter
		want   []string
	}{
		{"no filter", AnnotationProvenanceFilter{}, []string{aTag, aComment, aBookmark, bTag1, bTag2, bComment, cBookmark}},
		{"run", AnnotationProvenanceFilter{RunID: "run-A"}, []string{aTag, aComment, aBookmark}},
		{"scenario", AnnotationProvenanceFilter{ScenarioID: "triage"}, []string{aTag, aComment, aBookmark, cBookmark}},
		{"seed", AnnotationProvenanceFilter{SeedEventID: "seed-2"}, []string{bTag1, bTag2, bComment, cBookmark}},
		{"annotated event", AnnotationProvenanceFilter{EventID: "event-1"}, []string{aTag, aComment, bTag1, cBookmark}},
		{"type tag", AnnotationProvenanceFilter{AnnotationType: "tag"}, []string{aTag, bTag1, bTag2}},
		{"type comment", AnnotationProvenanceFilter{AnnotationType: "comment"}, []string{aComment, bComment}},
		{"type bookmark", AnnotationProvenanceFilter{AnnotationType: "bookmark"}, []string{aBookmark, cBookmark}},
		// Fields combine with AND.
		{"scenario and seed", AnnotationProvenanceFilter{ScenarioID: "triage", SeedEventID: "seed-2"}, []string{cBookmark}},
		{"run, event and type", AnnotationProvenanceFilter{RunID: "run-B", EventID: "event-2", AnnotationType: "comment"}, []string{bComment}},
		{"run and event without a common record", AnnotationProvenanceFilter{RunID: "run-C", EventID: "event-2"}, []string{}},
		// Values are compared exactly: no case folding, no pattern matching, and
		// a seed filter does not match the annotated event.
		{"unknown run", AnnotationProvenanceFilter{RunID: "run-Z"}, []string{}},
		{"scenario in other case", AnnotationProvenanceFilter{ScenarioID: "TRIAGE"}, []string{}},
		{"LIKE pattern", AnnotationProvenanceFilter{RunID: "run-%"}, []string{}},
		{"annotated event as seed", AnnotationProvenanceFilter{SeedEventID: "event-1"}, []string{}},
		{"seed as annotated event", AnnotationProvenanceFilter{EventID: "seed-1"}, []string{}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			records, err := store.GetAnnotationProvenance(test.filter)
			if err != nil {
				t.Fatalf("GetAnnotationProvenance(%+v) error = %v", test.filter, err)
			}
			// The run annotations route encodes the slice directly: no match must
			// be an empty list, not null.
			if records == nil {
				t.Fatalf("GetAnnotationProvenance(%+v) = nil, want an empty slice", test.filter)
			}
			if got := provenanceKeys(records); !slices.Equal(got, test.want) {
				t.Fatalf("GetAnnotationProvenance(%+v) =\n  %s\nwant\n  %s",
					test.filter, strings.Join(got, "\n  "), strings.Join(test.want, "\n  "))
			}
			for i := 1; i < len(records); i++ {
				if records[i].ID <= records[i-1].ID {
					t.Fatalf("records not in ID order: %d after %d", records[i].ID, records[i-1].ID)
				}
			}
		})
	}
}

func TestGetAnnotationProvenanceRejectsUnknownAnnotationType(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	mustAnnotate(t, "AddTagWithProvenance", store.AddTagWithProvenance("event-1", "suspicious",
		AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario"}))

	for _, annotationType := range []string{"Tag", "tags", " tag", "selection", "assessment"} {
		records, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{AnnotationType: annotationType})
		if err == nil || !strings.Contains(err.Error(), "annotation type must be tag, comment, or bookmark") {
			t.Fatalf("GetAnnotationProvenance(type %q) = %d records, error %v; want the annotation type error", annotationType, len(records), err)
		}
		if records != nil {
			t.Fatalf("GetAnnotationProvenance(type %q) returned records %#v with its error", annotationType, records)
		}
	}
}

func TestGetAnnotationProvenanceRecordFields(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	provenance := AnnotationProvenance{
		RunID: " run-1 ", ScenarioID: " scenario-1 ", SeedEventID: " seed-1 ",
		Relationship: " same-process-chain ", Reason: " child of the seed ",
	}
	before := time.Now().UTC().Add(-time.Minute)
	mustAnnotate(t, "AddTagWithProvenance", store.AddTagWithProvenance("event-1", "suspicious", provenance))
	mustAnnotate(t, "AddCommentWithProvenance", store.AddCommentWithProvenance("event-1", "agent note", provenance))
	mustAnnotate(t, "SetBookmarkWithProvenance", store.SetBookmarkWithProvenance("event-1", "agent label", provenance))
	comments, err := store.GetComments("event-1")
	if err != nil || len(comments) != 1 {
		t.Fatalf("GetComments() = %#v, err = %v; want the agent comment", comments, err)
	}

	records, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{EventID: "event-1"})
	if err != nil {
		t.Fatalf("GetAnnotationProvenance() error = %v", err)
	}
	if got, want := provenanceKeys(records), []string{
		"run-1 tag event-1 suspicious",
		"run-1 comment event-1 agent note",
		"run-1 bookmark event-1 agent label",
	}; !slices.Equal(got, want) {
		t.Fatalf("records = %q, want %q", got, want)
	}
	for _, record := range records {
		// Attribution is stored trimmed.
		want := AnnotationProvenance{
			RunID: "run-1", ScenarioID: "scenario-1", SeedEventID: "seed-1",
			Relationship: "same-process-chain", Reason: "child of the seed",
		}
		if record.Category != AnnotationCategoryAgent || record.Provenance.RunID != want.RunID ||
			record.Provenance.ScenarioID != want.ScenarioID || record.Provenance.SeedEventID != want.SeedEventID ||
			record.Provenance.Relationship != want.Relationship || record.Provenance.Reason != want.Reason ||
			record.Provenance.Metadata != nil {
			t.Fatalf("%s record = %+v, want category agent and provenance %+v", record.AnnotationType, record, want)
		}
		// Only comments are rows of their own; tags and bookmarks are identified
		// by event and value.
		if record.AnnotationType == "comment" {
			if record.AnnotationRowID == nil || *record.AnnotationRowID != comments[0].ID {
				t.Fatalf("comment record row ID = %v, want comment ID %d", record.AnnotationRowID, comments[0].ID)
			}
		} else if record.AnnotationRowID != nil {
			t.Fatalf("%s record row ID = %d, want none", record.AnnotationType, *record.AnnotationRowID)
		}
		if record.CreatedAt.Before(before) || record.RevertedAt != nil {
			t.Fatalf("%s record created %v, reverted %v; want a current creation time and no revert", record.AnnotationType, record.CreatedAt, record.RevertedAt)
		}
	}

	if _, err := store.RevertAgentAnnotations("run-1"); err != nil {
		t.Fatalf("RevertAgentAnnotations() error = %v", err)
	}
	records, err = store.GetAnnotationProvenance(AnnotationProvenanceFilter{EventID: "event-1"})
	if err != nil || len(records) != 3 {
		t.Fatalf("records after revert = %#v, err = %v; want all three kept for audit", records, err)
	}
	for _, record := range records {
		if record.RevertedAt == nil || record.RevertedAt.Before(before) {
			t.Fatalf("%s record reverted at %v after the revert", record.AnnotationType, record.RevertedAt)
		}
	}
}

func TestGetAnnotationProvenanceLimit(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// Writing 10,005 records through the API would take one transaction each,
	// so insert them in one statement. They are complete records, like those of
	// a run that tagged 10,005 events.
	const bulkRecords = 10005
	if _, err := store.db.Exec(`
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO annotation_provenance (annotation_type, event_id, value, category, run_id, scenario_id)
		SELECT 'tag', 'event-' || i, 'bulk', 'agent', 'run-bulk', 'scenario' FROM n`, bulkRecords); err != nil {
		t.Fatalf("insert bulk provenance: %v", err)
	}
	var firstID int64
	if err := store.db.QueryRow("SELECT MIN(id) FROM annotation_provenance").Scan(&firstID); err != nil {
		t.Fatalf("first provenance ID: %v", err)
	}
	other := AnnotationProvenance{RunID: "run-other", ScenarioID: "scenario"}
	for _, eventID := range []string{"other-1", "other-2", "other-3"} {
		mustAnnotate(t, "AddTagWithProvenance("+eventID+")", store.AddTagWithProvenance(eventID, "other", other))
	}

	tests := []struct {
		name   string
		filter AnnotationProvenanceFilter
		want   int
	}{
		{"zero defaults to 1000", AnnotationProvenanceFilter{}, 1000},
		{"negative defaults to 1000", AnnotationProvenanceFilter{Limit: -5}, 1000},
		{"one", AnnotationProvenanceFilter{Limit: 1}, 1},
		{"between default and cap", AnnotationProvenanceFilter{Limit: 2500}, 2500},
		{"cap", AnnotationProvenanceFilter{Limit: 10000}, 10000},
		{"above cap", AnnotationProvenanceFilter{Limit: 10001}, 10000},
		{"largest int", AnnotationProvenanceFilter{Limit: math.MaxInt}, 10000},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			records, err := store.GetAnnotationProvenance(test.filter)
			if err != nil {
				t.Fatalf("GetAnnotationProvenance(limit %d) error = %v", test.filter.Limit, err)
			}
			if len(records) != test.want {
				t.Fatalf("GetAnnotationProvenance(limit %d) = %d records, want %d", test.filter.Limit, len(records), test.want)
			}
			// The limit keeps the oldest records.
			for i, record := range records {
				if record.ID != firstID+int64(i) {
					t.Fatalf("record %d has ID %d, want %d: the limit must keep the first records in ID order", i, record.ID, firstID+int64(i))
				}
			}
		})
	}

	// The limit applies to the matching records, not to the table.
	records, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{RunID: "run-other", Limit: 2})
	if err != nil {
		t.Fatalf("GetAnnotationProvenance(run-other, limit 2) error = %v", err)
	}
	if got, want := provenanceKeys(records), []string{"run-other tag other-1 other", "run-other tag other-2 other"}; !slices.Equal(got, want) {
		t.Fatalf("GetAnnotationProvenance(run-other, limit 2) = %q, want %q", got, want)
	}

	// AfterID reads the matching records after it, so passing the last ID
	// returned reads every record once, in ID order.
	records, err = store.GetAnnotationProvenance(AnnotationProvenanceFilter{RunID: "run-other", AfterID: records[0].ID})
	if err != nil {
		t.Fatalf("GetAnnotationProvenance(run-other, after the first) error = %v", err)
	}
	if got, want := provenanceKeys(records), []string{"run-other tag other-2 other", "run-other tag other-3 other"}; !slices.Equal(got, want) {
		t.Fatalf("GetAnnotationProvenance(run-other, after the first) = %q, want %q", got, want)
	}
	filter := AnnotationProvenanceFilter{RunID: "run-bulk", Limit: 10000}
	read := 0
	for {
		page, err := store.GetAnnotationProvenance(filter)
		if err != nil {
			t.Fatalf("GetAnnotationProvenance(run-bulk, after %d) error = %v", filter.AfterID, err)
		}
		if len(page) == 0 {
			break
		}
		for i, record := range page {
			if record.ID != firstID+int64(read+i) {
				t.Fatalf("record %d has ID %d, want %d", read+i, record.ID, firstID+int64(read+i))
			}
		}
		read += len(page)
		filter.AfterID = page[len(page)-1].ID
	}
	if read != bulkRecords {
		t.Fatalf("paging by AfterID read %d records, want %d", read, bulkRecords)
	}
}

func TestGetAnnotationProvenanceCurrentOnly(t *testing.T) {
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	run1 := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario"}
	run2 := AnnotationProvenance{RunID: "run-2", ScenarioID: "scenario"}
	run3 := AnnotationProvenance{RunID: "run-3", ScenarioID: "scenario"}
	// removeWithoutEndingProvenance deletes an annotation row behind the store's
	// back and leaves its provenance record open, as older versions did when
	// they removed a tag or bookmark.
	removeWithoutEndingProvenance := func(statement string, args ...any) {
		t.Helper()
		if _, err := store.db.Exec(statement, args...); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}

	mustAnnotate(t, "tag-live", store.AddTagWithProvenance("tag-live", "T", run1))

	mustAnnotate(t, "tag-removed", store.AddTagWithProvenance("tag-removed", "T", run1))
	mustAnnotate(t, "remove tag-removed", store.DeleteTagWithCategory("tag-removed", "T", AnnotationCategoryAgent))

	// Only the analyst's tag of the same name is left.
	mustAnnotate(t, "tag-human-twin", store.AddTagWithProvenance("tag-human-twin", "T", run1))
	mustAnnotate(t, "tag-human-twin human", store.AddTag("tag-human-twin", "T", AnnotationCategoryHuman))
	removeWithoutEndingProvenance("DELETE FROM tags WHERE event_id = 'tag-human-twin' AND category = 'agent'")

	// run-1 and run-2 share the tag; undoing run-2 leaves it to run-1.
	mustAnnotate(t, "tag-shared run-1", store.AddTagWithProvenance("tag-shared", "T", run1))
	mustAnnotate(t, "tag-shared run-2", store.AddTagWithProvenance("tag-shared", "T", run2))

	mustAnnotate(t, "comment-live", store.AddCommentWithProvenance("comment-live", "note", run1))
	mustAnnotate(t, "comment-gone", store.AddCommentWithProvenance("comment-gone", "note", run1))
	removeWithoutEndingProvenance("DELETE FROM comments WHERE event_id = 'comment-gone'")
	// Two runs left the same note; only run-3's row is left.
	mustAnnotate(t, "comment-twin run-1", store.AddCommentWithProvenance("comment-twin", "note", run1))
	mustAnnotate(t, "comment-twin run-3", store.AddCommentWithProvenance("comment-twin", "note", run3))
	removeWithoutEndingProvenance(`DELETE FROM comments WHERE id = (
		SELECT annotation_row_id FROM annotation_provenance WHERE run_id = 'run-1' AND event_id = 'comment-twin')`)

	mustAnnotate(t, "bookmark-live", store.SetBookmarkWithProvenance("bookmark-live", "label", run1))
	// run-2 relabels run-1's bookmark. run-1's record stays open as the label a
	// revert of run-2 falls back to, but it no longer describes the bookmark.
	mustAnnotate(t, "bookmark-relabelled run-1", store.SetBookmarkWithProvenance("bookmark-relabelled", "first", run1))
	mustAnnotate(t, "bookmark-relabelled run-2", store.SetBookmarkWithProvenance("bookmark-relabelled", "second", run2))
	mustAnnotate(t, "bookmark-gone", store.SetBookmarkWithProvenance("bookmark-gone", "label", run1))
	removeWithoutEndingProvenance("DELETE FROM bookmarks WHERE event_id = 'bookmark-gone'")

	result, err := store.RevertAgentAnnotations("run-2")
	if err != nil {
		t.Fatalf("RevertAgentAnnotations(run-2) error = %v", err)
	}
	if result.TagsPreserved != 1 || result.BookmarksRestored != 1 {
		t.Fatalf("revert run-2 result = %+v, want the shared tag kept and the bookmark restored", result)
	}
	// Re-applied by run-2 after its revert, so run-2 has a current record again.
	mustAnnotate(t, "bookmark-relabelled run-2 again", store.SetBookmarkWithProvenance("bookmark-relabelled", "second", run2))

	all, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{})
	if err != nil {
		t.Fatalf("GetAnnotationProvenance() error = %v", err)
	}
	current, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{CurrentOnly: true})
	if err != nil {
		t.Fatalf("GetAnnotationProvenance(current) error = %v", err)
	}
	describe := func(records []AnnotationProvenanceRecord) []string {
		lines := make([]string, 0, len(records))
		for _, record := range records {
			state := "open"
			if record.RevertedAt != nil {
				state = "ended"
			}
			lines = append(lines, provenanceKey(record)+" "+state)
		}
		return lines
	}
	wantAll := []string{
		"run-1 tag tag-live T open",
		"run-1 tag tag-removed T ended",
		"run-1 tag tag-human-twin T open",
		"run-1 tag tag-shared T open",
		"run-2 tag tag-shared T ended",
		"run-1 comment comment-live note open",
		"run-1 comment comment-gone note open",
		"run-1 comment comment-twin note open",
		"run-3 comment comment-twin note open",
		"run-1 bookmark bookmark-live label open",
		"run-1 bookmark bookmark-relabelled first open",
		"run-2 bookmark bookmark-relabelled second ended",
		"run-1 bookmark bookmark-gone label open",
		"run-2 bookmark bookmark-relabelled second open",
	}
	if got := describe(all); !slices.Equal(got, wantAll) {
		t.Fatalf("all records =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(wantAll, "\n  "))
	}
	// Current records are open and describe an annotation that exists now: an
	// agent tag of that name, the record's own comment row, or an agent
	// bookmark with the recorded label.
	wantCurrent := []string{
		"run-1 tag tag-live T open",
		"run-1 tag tag-shared T open",
		"run-1 comment comment-live note open",
		"run-3 comment comment-twin note open",
		"run-1 bookmark bookmark-live label open",
		"run-2 bookmark bookmark-relabelled second open",
	}
	if got := describe(current); !slices.Equal(got, wantCurrent) {
		t.Fatalf("current records =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(wantCurrent, "\n  "))
	}

	// CurrentOnly combines with the other filters.
	currentRun1Bookmarks, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{
		RunID: "run-1", AnnotationType: "bookmark", CurrentOnly: true,
	})
	if err != nil {
		t.Fatalf("GetAnnotationProvenance(run-1 current bookmarks) error = %v", err)
	}
	if got, want := provenanceKeys(currentRun1Bookmarks), []string{"run-1 bookmark bookmark-live label"}; !slices.Equal(got, want) {
		t.Fatalf("current run-1 bookmarks = %q, want %q", got, want)
	}
}

// A record the store cannot read fails the whole read rather than being left
// out, but only when the filters select it.
func TestGetAnnotationProvenanceReportsUnreadableRecords(t *testing.T) {
	tests := []struct {
		name    string
		insert  string
		wantErr string
	}{
		{
			name: "no run",
			insert: `INSERT INTO annotation_provenance (annotation_type, event_id, value, category, run_id, scenario_id)
				VALUES ('tag', 'event-1', 'T', 'agent', '', 'scenario')`,
			wantErr: "has incomplete attribution",
		},
		{
			name: "no scenario",
			insert: `INSERT INTO annotation_provenance (annotation_type, event_id, value, category, run_id, scenario_id)
				VALUES ('tag', 'event-1', 'T', 'agent', 'run-1', '')`,
			wantErr: "has incomplete attribution",
		},
		{
			name: "metadata not JSON",
			insert: `INSERT INTO annotation_provenance (annotation_type, event_id, value, category, run_id, scenario_id, metadata_json)
				VALUES ('tag', 'event-1', 'T', 'agent', 'run-1', 'scenario', '{')`,
			wantErr: "parse annotation provenance metadata",
		},
		{
			name: "creation time not a timestamp",
			insert: `INSERT INTO annotation_provenance (annotation_type, event_id, value, category, run_id, scenario_id, created_at)
				VALUES ('tag', 'event-1', 'T', 'agent', 'run-1', 'scenario', 'yesterday')`,
			wantErr: "parse annotation provenance timestamp",
		},
		{
			name: "revert time not a timestamp",
			insert: `INSERT INTO annotation_provenance (annotation_type, event_id, value, category, run_id, scenario_id, reverted_at)
				VALUES ('tag', 'event-1', 'T', 'agent', 'run-1', 'scenario', 'later')`,
			wantErr: "parse reverted annotation provenance timestamp",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store, err := NewAnnotationsStore(t.TempDir())
			if err != nil {
				t.Fatalf("NewAnnotationsStore() error = %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			mustAnnotate(t, "AddTagWithProvenance", store.AddTagWithProvenance("event-2", "T",
				AnnotationProvenance{RunID: "run-2", ScenarioID: "scenario"}))
			if _, err := store.db.Exec(test.insert); err != nil {
				t.Fatalf("insert unreadable record: %v", err)
			}

			records, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{})
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("GetAnnotationProvenance() = %d records, error %v; want an error containing %q", len(records), err, test.wantErr)
			}
			if records != nil {
				t.Fatalf("GetAnnotationProvenance() returned records %#v with its error", records)
			}

			others, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{EventID: "event-2"})
			if err != nil || len(others) != 1 {
				t.Fatalf("GetAnnotationProvenance(event-2) = %#v, err = %v; want the readable record", others, err)
			}
		})
	}
}
