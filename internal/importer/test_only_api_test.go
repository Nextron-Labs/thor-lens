package importer

import (
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

// Single-line parsing shorthands that production code does not call (it works
// on the diagnostic-aware variants through the line pipeline) but tests use to
// parse one record in isolation.

// processLine parses a single audit trail JSONL line and extracts timeline events
func processLine(caseName, line string, registry *types.Registry) ([]timeline.Event, error) {
	events, _, err := processAuditTrailLine(caseName, line, registry, &legacyEnvelopeTimes{})
	return events, err
}

// processThorLogLine parses a standard THOR JSON log line into a timeline event
func processThorLogLine(caseName, line string) ([]timeline.Event, error) {
	events, _, err := processThorLogLineDetailed(caseName, line, types.NewRegistry())
	return events, err
}
