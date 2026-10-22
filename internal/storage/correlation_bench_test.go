package storage

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// BenchmarkReferenceCorrelation times both reference lookups of
// find_related_events with 1 to 500 target IDs on a generated case in which
// every event carries THOR-style references (one or two targets). Every
// find_related_events call makes a reverse lookup with two IDs.
//
// THOR_LENS_BENCH_EVENTS sets the number of events (default 200,000).
// THOR_LENS_BENCH_MEMORY_LIMIT sets DuckDB's memory_limit, for example 8GB, so
// that a query whose memory grows with the number of IDs fails early instead of
// taking most of the machine's memory.
func BenchmarkReferenceCorrelation(b *testing.B) {
	count := 200000
	if value := os.Getenv("THOR_LENS_BENCH_EVENTS"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed <= 0 {
			b.Fatalf("THOR_LENS_BENCH_EVENTS=%q is not a positive number", value)
		}
		count = parsed
	}
	caseDir := b.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		b.Fatalf("NewParquetWriter() error = %v", err)
	}
	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < count; i++ {
		objectID := fmt.Sprintf("%08x-0000-4000-8000-%012x", i, i*7919)
		var references string
		switch i % 4 {
		case 0:
			references = fmt.Sprintf(`[{"target_id":"File:C:\\Windows\\System32\\mod%06d.dll","relation_name":"image","relation_type":"derived from"}]`, i%50000)
		case 1:
			next := (i + 1) % count
			references = fmt.Sprintf(`[{"target_id":"%08x-0000-4000-8000-%012x","relation_name":"parent","relation_type":"relates to"},{"target_id":"File:/var/log/app%05d.log","relation_name":"origin","relation_type":"derived from"}]`, next, next*7919, i%20000)
		case 2:
			references = fmt.Sprintf(`[{"target_id":"Process:%d","relation_name":"parent","relation_type":"relates to"},{"target_id":"File:C:\\Users\\u%03d\\AppData\\x.exe","relation_name":"input","relation_type":"derived from"}]`, i%30000, i%500)
		default:
			references = fmt.Sprintf(`[{"target_id":"File:/Users/u%03d/Library/LaunchAgents/com.example.%05d.plist","relation_name":"origin","relation_type":"derived from"}]`, i%300, i%10000)
		}
		ts := base.Add(time.Duration(i) * 13 * time.Second)
		if err := writer.Write(timeline.Event{
			EventID:       timeline.GenerateEventID("bench", objectID, "file", "MODIFIED", ts),
			ObjectID:      objectID,
			Ts:            ts,
			TsPrecision:   "second",
			TimeKind:      "MODIFIED",
			ObjectType:    "file",
			Title:         "file",
			Entity:        fmt.Sprintf(`C:\data\file%07d.bin`, i),
			RawObject:     fmt.Sprintf(`{"type":"file","path":"C:\\data\\file%07d.bin"}`, i),
			RawReferences: references,
			Hostname:      fmt.Sprintf("host-%02d", i%16),
			ScanID:        fmt.Sprintf("scan-%02d", i%16),
		}); err != nil {
			b.Fatalf("write event %d: %v", i, err)
		}
	}
	if err := writer.Flush(); err != nil {
		b.Fatalf("Flush() error = %v", err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		b.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	b.Cleanup(func() { _ = engine.Close() })
	if limit := os.Getenv("THOR_LENS_BENCH_MEMORY_LIMIT"); limit != "" {
		if _, err := engine.db.Exec("SET memory_limit = '" + strings.ReplaceAll(limit, "'", "''") + "'"); err != nil {
			b.Fatalf("set memory_limit: %v", err)
		}
	}

	ctx := context.Background()
	for _, targets := range []int{1, 2, 20, 100, 500} {
		// One referenced target and one existing object ID, the rest unknown.
		ids := make([]string, targets)
		for i := range ids {
			ids[i] = fmt.Sprintf("ffffffff-0000-4000-8000-%012d", i)
		}
		ids[0] = `File:C:\Windows\System32\mod000004.dll`
		if targets > 1 {
			ids[1] = fmt.Sprintf("%08x-0000-4000-8000-%012x", 8, 8*7919)
		}
		b.Run(fmt.Sprintf("referencing/targets=%d", targets), func(b *testing.B) {
			for b.Loop() {
				events, err := engine.GetEventsReferencingIDsForCorrelationContext(ctx, ids, 51)
				if err != nil {
					b.Fatal(err)
				}
				if len(events) == 0 {
					b.Fatal("no event references the known target")
				}
			}
		})
		b.Run(fmt.Sprintf("matching/targets=%d", targets), func(b *testing.B) {
			for b.Loop() {
				if _, err := engine.GetEventsMatchingReferenceIDsForCorrelationContext(ctx, ids, 51); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
