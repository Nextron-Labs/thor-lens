package storage

import (
	"context"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// Test-only shorthands that acquire and release their own query-generation
// lease. Production callers pin the whole request to one lease and call the
// WithLease forms.

// AnalyzePopulationContext pins all SQL statements and metadata-derived
// denominators to one query generation.
func (e *DuckDBEngine) AnalyzePopulationContext(ctx context.Context, query PopulationQuery) (*PopulationAnalysis, error) {
	lease, err := e.AcquireQueryGeneration(query.ExpectedGeneration)
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	return e.AnalyzePopulationWithLeaseContext(ctx, lease, query)
}

// ListPopulationScansContext returns metadata-backed and event-only scans from
// one pinned generation.
func (e *DuckDBEngine) ListPopulationScansContext(ctx context.Context, meta *timeline.IngestionMeta, expectedGeneration uint64) (*PopulationScanList, error) {
	lease, err := e.AcquireQueryGeneration(expectedGeneration)
	if err != nil {
		return nil, err
	}
	defer lease.Release()
	return e.ListPopulationScansWithLeaseContext(ctx, lease, meta)
}
