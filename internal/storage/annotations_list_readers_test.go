package storage

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// The batch readers query their IDs in chunks of 500. Every event must come
// back with its own annotations and assessments below, at and above a chunk
// boundary, also when the request repeats IDs or has a blank one. The
// annotation readers look an ID up as given, as the annotation writers store
// it; the assessment reader trims it, as the assessment writer does.
func TestBatchReadersAtChunkBoundaries(t *testing.T) {
	store := openAnnotationsStore(t)
	eventIDs := make([]string, 501)
	assessedAt := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	for i := range eventIDs {
		eventID := fmt.Sprintf("event-%03d", i)
		eventIDs[i] = eventID
		assessment := validAIAssessment(eventID, "run-1", "scenario-a", assessedAt)
		assessment.EvidenceEventIDs = []string{eventID, "support-" + eventID}
		for _, write := range []func() error{
			func() error { return store.AddTag(eventID, "tag-"+eventID, AnnotationCategoryHuman) },
			func() error { return store.SetBookmark(eventID, "label-"+eventID) },
			func() error { return store.AddComment(eventID, "comment-"+eventID) },
			func() error { _, err := store.UpsertAIAssessment(assessment); return err },
		} {
			if err := write(); err != nil {
				t.Fatalf("seed %s: %v", eventID, err)
			}
		}
	}

	for _, count := range []int{499, 500, 501} {
		t.Run(fmt.Sprintf("%d events", count), func(t *testing.T) {
			request := append(slices.Clone(eventIDs[:count]), "", eventIDs[0], eventIDs[count-1])

			summaries, err := store.GetEventAnnotationsBatch(request)
			if err != nil {
				t.Fatalf("GetEventAnnotationsBatch() error = %v", err)
			}
			full, err := store.GetEventAnnotationsFullBatch(request)
			if err != nil {
				t.Fatalf("GetEventAnnotationsFullBatch() error = %v", err)
			}
			assessments, err := store.GetEffectiveAIAssessmentsBatch(request)
			if err != nil {
				t.Fatalf("GetEffectiveAIAssessmentsBatch() error = %v", err)
			}
			if len(summaries) != count || len(full) != count || len(assessments) != count {
				t.Fatalf("events returned: summaries %d, full %d, assessments %d; want %d each",
					len(summaries), len(full), len(assessments), count)
			}
			for _, eventID := range eventIDs[:count] {
				summary, annotations := summaries[eventID], full[eventID]
				if summary == nil || annotations == nil {
					t.Fatalf("%s: summary %v, annotations %v", eventID, summary, annotations)
				}
				if len(summary.Tags) != 1 || summary.Tags[0].Name != "tag-"+eventID ||
					!slices.Equal(summary.BookmarkCategories, []string{AnnotationCategoryHuman}) || summary.CommentCount != 1 {
					t.Fatalf("%s summary = %+v", eventID, summary)
				}
				if len(annotations.Bookmarks) != 1 || annotations.Bookmarks[0].Label != "label-"+eventID ||
					len(annotations.Comments) != 1 || annotations.Comments[0].Comment != "comment-"+eventID {
					t.Fatalf("%s annotations = %+v", eventID, annotations)
				}
				if got := assessments[eventID]; len(got) != 1 || got[0].EventID != eventID ||
					!slices.Equal(got[0].EvidenceEventIDs, []string{eventID, "support-" + eventID}) {
					t.Fatalf("%s assessments = %+v", eventID, got)
				}
			}
		})
	}

	t.Run("no events", func(t *testing.T) {
		for _, request := range [][]string{nil, {""}} {
			summaries, err := store.GetEventAnnotationsBatch(request)
			if err != nil || summaries == nil || len(summaries) != 0 {
				t.Fatalf("GetEventAnnotationsBatch(%q) = %v, %v; want an empty map", request, summaries, err)
			}
			full, err := store.GetEventAnnotationsFullBatch(request)
			if err != nil || full == nil || len(full) != 0 {
				t.Fatalf("GetEventAnnotationsFullBatch(%q) = %v, %v; want an empty map", request, full, err)
			}
		}
		for _, request := range [][]string{nil, {"", " "}} {
			assessments, err := store.GetEffectiveAIAssessmentsBatch(request)
			if err != nil || assessments == nil || len(assessments) != 0 {
				t.Fatalf("GetEffectiveAIAssessmentsBatch(%q) = %v, %v; want an empty map", request, assessments, err)
			}
		}
	})

	t.Run("blanks around an ID", func(t *testing.T) {
		const padded = " event-000 "
		summaries, err := store.GetEventAnnotationsBatch([]string{padded})
		if err != nil {
			t.Fatalf("GetEventAnnotationsBatch() error = %v", err)
		}
		if got := summaries[padded]; len(summaries) != 1 || got == nil || len(got.Tags) != 0 || got.Bookmarked || got.CommentCount != 0 {
			t.Fatalf("GetEventAnnotationsBatch(%q) = %v, want only %q without annotations", padded, summaries, padded)
		}
		assessments, err := store.GetEffectiveAIAssessmentsBatch([]string{padded})
		if err != nil {
			t.Fatalf("GetEffectiveAIAssessmentsBatch() error = %v", err)
		}
		if got := assessments["event-000"]; len(assessments) != 1 || len(got) != 1 {
			t.Fatalf("GetEffectiveAIAssessmentsBatch(%q) = %v, want the assessment of event-000", padded, assessments)
		}
	})
}

// The readers that return a list of strings return nil when nothing matches,
// which the HTTP API encodes as null, except GetAIAssessedEventIDs, which
// returns an empty list.
func TestStringListReaders(t *testing.T) {
	store := openAnnotationsStore(t)
	selectionID, err := store.CreateSelection("triage")
	if err != nil {
		t.Fatalf("CreateSelection() error = %v", err)
	}
	readers := []struct {
		name string
		read func() ([]string, error)
		want []string
	}{
		{"selection events", func() ([]string, error) { return store.GetSelectionEvents(selectionID) }, []string{"event-1", "event-2"}},
		{"events with any tag", func() ([]string, error) { return store.GetEventIDsByTags([]string{"beacon", "reviewed"}, "or") }, []string{"event-1", "event-2"}},
		{"events with every tag", func() ([]string, error) { return store.GetEventIDsByTags([]string{"beacon", "reviewed"}, "and") }, []string{"event-1"}},
		{"tagged events", store.GetTaggedEventIDs, []string{"event-1", "event-2"}},
		{"events with agent tags", func() ([]string, error) {
			return store.GetTaggedEventIDsByCategories([]string{AnnotationCategoryAgent, "agent:triage"})
		}, []string{"event-1"}},
		{"bookmarked events", store.GetBookmarkedEventIDs, []string{"event-2"}},
		{"commented events", func() ([]string, error) {
			return store.GetCommentedEventIDsByCategories([]string{AnnotationCategoryHuman})
		}, []string{"event-3"}},
		{"exclusion patterns", store.GetExclusionPatterns, []string{"C:\\Windows\\*", "svchost.exe"}},
		{"assessed events", store.GetAIAssessedEventIDs, []string{"event-1", "event-3"}},
	}
	for _, reader := range readers {
		got, err := reader.read()
		if err != nil {
			t.Fatalf("%s on an empty store: %v", reader.name, err)
		}
		if reader.name == "assessed events" {
			if got == nil || len(got) != 0 {
				t.Fatalf("%s on an empty store = %#v, want an empty list", reader.name, got)
			}
		} else if got != nil {
			t.Fatalf("%s on an empty store = %#v, want nil", reader.name, got)
		}
	}

	assessedAt := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	reverted := validAIAssessment("event-2", "run-2", "scenario-a", assessedAt)
	for _, write := range []func() error{
		func() error { return store.AddToSelection(selectionID, "event-2") },
		func() error { return store.AddToSelection(selectionID, "event-1") },
		func() error { return store.AddTag("event-1", "beacon", AnnotationCategoryAgent) },
		func() error { return store.AddTag("event-1", "reviewed", AnnotationCategoryHuman) },
		func() error { return store.AddTag("event-2", "reviewed", AnnotationCategoryHuman) },
		func() error { return store.SetBookmark("event-2", "") },
		func() error { return store.AddComment("event-3", "analyst note") },
		func() error { return store.AddCommentWithCategory("event-4", "agent note", AnnotationCategoryAgent) },
		func() error { _, _, err := store.AddExclusionFilter("svchost.exe", "entity"); return err },
		func() error { _, _, err := store.AddExclusionFilter("C:\\Windows\\*", "path"); return err },
		func() error {
			_, err := store.UpsertAIAssessment(validAIAssessment("event-3", "run-1", "scenario-a", assessedAt))
			return err
		},
		func() error {
			_, err := store.UpsertAIAssessment(validAIAssessment("event-1", "run-1", "scenario-a", assessedAt))
			return err
		},
		func() error { _, err := store.UpsertAIAssessment(reverted); return err },
		func() error { _, err := store.RevertAgentAnnotations("run-2"); return err },
	} {
		if err := write(); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	for _, reader := range readers {
		got, err := reader.read()
		if err != nil {
			t.Fatalf("%s: %v", reader.name, err)
		}
		slices.Sort(got)
		if !slices.Equal(got, reader.want) {
			t.Errorf("%s = %q, want %q", reader.name, got, reader.want)
		}
	}
	if got, err := store.GetAIAssessedEventIDs(); err != nil || !slices.IsSorted(got) {
		t.Errorf("GetAIAssessedEventIDs() = %q, %v; want them sorted", got, err)
	}
}

// The list and batch readers report a result set that fails while they read
// it instead of returning what they read before the failure.
func TestListReadersReportRowIterationFailures(t *testing.T) {
	seed := func(t *testing.T, store *AnnotationsStore) {
		t.Helper()
		selectionID, err := store.CreateSelection("triage")
		if err != nil {
			t.Fatalf("CreateSelection() error = %v", err)
		}
		assessment := validAIAssessment("event-1", "run-1", "scenario-a", time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC))
		for _, write := range []func() error{
			func() error { return store.AddToSelection(selectionID, "event-1") },
			func() error { return store.AddTag("event-1", "beacon", AnnotationCategoryAgent) },
			func() error { _, _, err := store.AddExclusionFilter("svchost.exe", "entity"); return err },
			func() error { _, err := store.UpsertAIAssessment(assessment); return err },
		} {
			if err := write(); err != nil {
				t.Fatalf("seed: %v", err)
			}
		}
	}
	for _, reader := range []struct {
		name string
		read func(store *AnnotationsStore) error
	}{
		{"selection events", func(store *AnnotationsStore) error { _, err := store.GetSelectionEvents(1); return err }},
		{"events by tags", func(store *AnnotationsStore) error {
			_, err := store.GetEventIDsByTags([]string{"beacon"}, "and")
			return err
		}},
		{"events by category", func(store *AnnotationsStore) error {
			_, err := store.GetTaggedEventIDsByCategories([]string{AnnotationCategoryAgent})
			return err
		}},
		{"exclusion patterns", func(store *AnnotationsStore) error { _, err := store.GetExclusionPatterns(); return err }},
		{"assessed events", func(store *AnnotationsStore) error { _, err := store.GetAIAssessedEventIDs(); return err }},
		{"effective assessments", func(store *AnnotationsStore) error {
			_, err := store.GetEffectiveAIAssessmentsBatch([]string{"event-1"})
			return err
		}},
	} {
		t.Run(reader.name, func(t *testing.T) {
			requireRowsFailuresSurface(t, seed, reader.read, nil)
		})
	}
}
