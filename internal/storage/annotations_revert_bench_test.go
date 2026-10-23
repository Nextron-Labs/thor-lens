package storage

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// BenchmarkRevertAgentAnnotations times undoing one large run. The run tagged
// every event twice, commented on it and bookmarked it (four provenance
// records per event); on every tenth event another run had already added one
// of the tags and a bookmark, so the revert keeps that tag and restores that
// label. The revert holds the database's write lock for its whole duration.
//
// THOR_LENS_BENCH_REVERT_EVENTS sets the number of events (default 20,000).
// Every iteration reverts a fresh copy of the same database, for example:
//
//	go test -run '^$' -bench BenchmarkRevertAgentAnnotations -benchtime 5x ./internal/storage/
func BenchmarkRevertAgentAnnotations(b *testing.B) {
	events := 20000
	if value := os.Getenv("THOR_LENS_BENCH_REVERT_EVENTS"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed <= 0 {
			b.Fatalf("THOR_LENS_BENCH_REVERT_EVENTS=%q is not a positive number", value)
		}
		events = parsed
	}
	template := seedRevertBenchmarkDatabase(b, events)
	shared := (events + 9) / 10
	want := AgentAnnotationRevertResult{
		RunID:             "run-1",
		TagsRemoved:       2*events - shared,
		TagsPreserved:     shared,
		CommentsRemoved:   events,
		BookmarksRemoved:  events - shared,
		BookmarksRestored: shared,
	}

	b.Run(fmt.Sprintf("events=%d", events), func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			dir := b.TempDir()
			copyRevertBenchmarkDatabase(b, template, filepath.Join(dir, "annotations.sqlite"))
			store, err := NewAnnotationsStore(dir)
			if err != nil {
				b.Fatalf("NewAnnotationsStore() error = %v", err)
			}
			b.StartTimer()
			result, err := store.RevertAgentAnnotations("run-1")
			b.StopTimer()
			if err != nil {
				b.Fatalf("RevertAgentAnnotations() error = %v", err)
			}
			if result != want {
				b.Fatalf("RevertAgentAnnotations() = %+v, want %+v", result, want)
			}
			if err := store.Close(); err != nil {
				b.Fatalf("Close() error = %v", err)
			}
		}
	})
}

// seedRevertBenchmarkDatabase writes the benchmark's annotations through the
// store's own writers and returns the path of the closed database file.
func seedRevertBenchmarkDatabase(b *testing.B, events int) string {
	b.Helper()
	dir := b.TempDir()
	store, err := NewAnnotationsStore(dir)
	if err != nil {
		b.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	run1 := AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario"}
	run2 := AnnotationProvenance{RunID: "run-2", ScenarioID: "scenario"}
	for i := 0; i < events; i++ {
		eventID := fmt.Sprintf("event-%06d", i)
		if i%10 == 0 {
			if err := store.AddTagWithProvenance(eventID, "suspicious", run2); err != nil {
				b.Fatalf("AddTagWithProvenance(run-2) error = %v", err)
			}
			if err := store.SetBookmarkWithProvenance(eventID, "run-2 label", run2); err != nil {
				b.Fatalf("SetBookmarkWithProvenance(run-2) error = %v", err)
			}
		}
		if err := store.AddTagWithProvenance(eventID, "suspicious", run1); err != nil {
			b.Fatalf("AddTagWithProvenance(run-1) error = %v", err)
		}
		if err := store.AddTagWithProvenance(eventID, "persistence", run1); err != nil {
			b.Fatalf("AddTagWithProvenance(run-1) error = %v", err)
		}
		if err := store.AddCommentWithProvenance(eventID, "agent note", run1); err != nil {
			b.Fatalf("AddCommentWithProvenance(run-1) error = %v", err)
		}
		if err := store.SetBookmarkWithProvenance(eventID, "run-1 label", run1); err != nil {
			b.Fatalf("SetBookmarkWithProvenance(run-1) error = %v", err)
		}
	}
	// Closing the last connection checkpoints the write-ahead log into the
	// database file, so the file alone holds every annotation.
	if err := store.Close(); err != nil {
		b.Fatalf("Close() error = %v", err)
	}
	return filepath.Join(dir, "annotations.sqlite")
}

func copyRevertBenchmarkDatabase(b *testing.B, source, target string) {
	b.Helper()
	in, err := os.Open(source)
	if err != nil {
		b.Fatalf("open benchmark database: %v", err)
	}
	defer in.Close()
	out, err := os.Create(target)
	if err != nil {
		b.Fatalf("create benchmark database copy: %v", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		b.Fatalf("copy benchmark database: %v", err)
	}
	if err := out.Close(); err != nil {
		b.Fatalf("copy benchmark database: %v", err)
	}
}
