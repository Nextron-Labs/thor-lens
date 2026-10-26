package storage

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// BenchmarkScanStateQueriesWithManyScans times the facet counts and the event
// page of a receiver case whose meta.json lists many scans, with and without a
// scan-state filter. Every scan has five events; every tenth scan is still
// receiving, the others are complete.
//
// THOR_LENS_BENCH_SCANS sets the number of scans (default 2,000), for example:
//
//	THOR_LENS_BENCH_SCANS=10000 go test ./internal/storage -run '^$' -bench ScanStateQueries -benchtime=3x
func BenchmarkScanStateQueriesWithManyScans(b *testing.B) {
	scans := 2000
	if value := os.Getenv("THOR_LENS_BENCH_SCANS"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed <= 0 {
			b.Fatalf("THOR_LENS_BENCH_SCANS=%q is not a positive number", value)
		}
		scans = parsed
	}
	caseDir := b.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		b.Fatal(err)
	}
	base := time.Date(2026, 8, 24, 12, 0, 0, 0, time.UTC)
	meta := &timeline.IngestionMeta{NetworkReceived: true, Lifecycle: "open"}
	for scan := range scans {
		hostname, scanID := fmt.Sprintf("host-%05d", scan/2), fmt.Sprintf("scan-%08d", scan)
		meta.Scans = append(meta.Scans, timeline.IngestionScanMeta{
			ScanEvidence: timeline.ScanEvidence{
				Hostname: hostname, ScanID: scanID, FinishObserved: scan%10 != 9,
			},
		})
		for event := range 5 {
			id := fmt.Sprintf("%08x%08x", scan, event)
			if err := writer.Write(timeline.Event{
				EventID: id, ObjectID: id, Ts: base.Add(time.Duration(event) * time.Minute), TsPrecision: "second",
				TimeKind: "MODIFIED", ObjectType: "file", Title: id, Entity: id, RawObject: `{}`,
				Hostname: hostname, ScanID: scanID,
			}); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := writer.Close(); err != nil {
		b.Fatal(err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = engine.Close() })
	resolver := NewScanStateResolver(meta)
	ctx := context.Background()
	for _, states := range [][]string{nil, {string(ScanStateReceiving)}, {string(ScanStateUnknown)}} {
		filter := EventsFilter{IncludeUntimed: true, Scan: resolver.ResolveFilter(states, false)}
		b.Run(fmt.Sprintf("facet counts states=%v", states), func(b *testing.B) {
			for range b.N {
				if _, err := engine.GetFilteredCountsWithFilterContext(ctx, filter); err != nil {
					b.Fatal(err)
				}
			}
		})
		page := filter
		page.Limit = 100
		b.Run(fmt.Sprintf("event page states=%v", states), func(b *testing.B) {
			for range b.N {
				if _, err := engine.GetEventsContext(ctx, page); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
