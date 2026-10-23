package mcp

import (
	"context"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/mark3labs/mcp-go/mcp"
)

// CaseInfoResponse contains case metadata for API responses
type CaseInfoResponse struct {
	CaseName                      string                  `json:"case_name"`
	SourceFile                    string                  `json:"source_file"`
	SourceFiles                   []string                `json:"source_files,omitempty"`
	SourceFormat                  string                  `json:"source_format,omitempty"`
	Hostnames                     []string                `json:"hostnames,omitempty"`
	ImportTime                    time.Time               `json:"import_time"`
	ToolVersion                   string                  `json:"tool_version"`
	InputLines                    int64                   `json:"input_lines"`
	NormalizedLines               int64                   `json:"normalized_lines,omitempty"`
	FallbackLines                 int64                   `json:"fallback_lines,omitempty"`
	ParseErrors                   int64                   `json:"parse_errors"`
	TimestampErrors               int64                   `json:"timestamp_errors,omitempty"`
	ImportDiagnostics             int64                   `json:"import_diagnostics,omitempty"`
	ParseErrorReport              string                  `json:"parse_error_report,omitempty"`
	TimelineRows                  int64                   `json:"timeline_rows"`
	UntimedRows                   int64                   `json:"untimed_rows,omitempty"`
	SourceRecords                 int64                   `json:"source_records,omitempty"`
	TimelineTimedRows             int64                   `json:"timeline_timed_rows,omitempty"`
	ObservationOnlyRows           int64                   `json:"observation_only_rows,omitempty"`
	FullyUntimedRows              int64                   `json:"fully_untimed_rows,omitempty"`
	AssessmentSourceRecords       int64                   `json:"assessment_source_records,omitempty"`
	TimedAssessmentRecords        int64                   `json:"timed_assessment_records,omitempty"`
	DetectionBearingSourceRecords int64                   `json:"detection_bearing_source_records,omitempty"`
	MinTs                         *time.Time              `json:"min_ts,omitempty"`
	MaxTs                         *time.Time              `json:"max_ts,omitempty"`
	ObjectTypeCounts              map[string]int64        `json:"object_type_counts"`
	SourceObjectTypeCounts        map[string]int64        `json:"source_object_type_counts,omitempty"`
	TimeBasisCounts               map[string]int64        `json:"time_basis_counts,omitempty"`
	RecordKindCounts              map[string]int64        `json:"record_kind_counts,omitempty"`
	SkippedFiles                  []string                `json:"skipped_files,omitempty"`
	Ingestion                     *timeline.IngestionMeta `json:"ingestion,omitempty"`
	DataVersion                   uint64                  `json:"data_version"`
	PopulationContext             populationContext       `json:"population_context"`
}

// registerCaseInfoTools registers case information tools
func (h *Handler) registerCaseInfoTools() {
	// get_case_info - Get case metadata
	h.addTool(mcp.NewTool("get_case_info",
		mcp.WithDescription("Get the case/population overview: source files and format, observed hostnames, import and timeline counts, scan lifecycle/completeness context, and the current data version."),
	), h.handleGetCaseInfo)

	// get_object_type_counts - Get event counts by object type
	h.addTool(mcp.NewTool("get_object_type_counts",
		mcp.WithDescription("Get timeline-row counts grouped by object type, with population_context explaining incomplete scans and denominator eligibility."),
	), h.handleGetObjectTypeCounts)

	// get_time_kind_counts - Get event counts by time_kind
	h.addTool(mcp.NewTool("get_time_kind_counts",
		mcp.WithDescription("Get timeline-row counts grouped by time_kind, with population_context explaining incomplete scans and denominator eligibility."),
	), h.handleGetTimeKindCounts)
}

// buildCaseInfo creates a CaseInfoResponse from the loaded metadata
func (h *Handler) buildCaseInfo(ctx context.Context) (CaseInfoResponse, error) {
	snapshot, err := h.querySnapshot(ctx)
	if err != nil {
		return CaseInfoResponse{}, err
	}
	meta := snapshot.meta
	sourceRecords := meta.SourceRecords
	if sourceRecords == 0 && meta.InputLines > 0 {
		sourceRecords = meta.InputLines
	}
	timelineTimedRows := meta.TimelineTimedRows
	fullyUntimedRows := meta.FullyUntimedRows
	if timelineTimedRows == 0 && meta.ObservationOnlyRows == 0 && fullyUntimedRows == 0 && meta.TimelineRows > 0 {
		timelineTimedRows = meta.TimelineRows - meta.UntimedRows
		fullyUntimedRows = meta.UntimedRows
	}
	sourceObjectTypeCounts := meta.SourceObjectTypeCounts
	return CaseInfoResponse{
		CaseName:                      meta.CaseName,
		SourceFile:                    meta.SourceFile,
		SourceFiles:                   append([]string(nil), meta.SourceFiles...),
		SourceFormat:                  meta.SourceFormat,
		Hostnames:                     append([]string(nil), meta.Hostnames...),
		ImportTime:                    meta.ImportTime,
		ToolVersion:                   meta.ToolVersion,
		InputLines:                    meta.InputLines,
		NormalizedLines:               meta.NormalizedLines,
		FallbackLines:                 meta.FallbackLines,
		ParseErrors:                   meta.ParseErrors,
		TimestampErrors:               meta.TimestampErrors,
		ImportDiagnostics:             meta.ImportDiagnostics,
		ParseErrorReport:              meta.ParseErrorReport,
		TimelineRows:                  meta.TimelineRows,
		UntimedRows:                   meta.UntimedRows,
		SourceRecords:                 sourceRecords,
		TimelineTimedRows:             timelineTimedRows,
		ObservationOnlyRows:           meta.ObservationOnlyRows,
		FullyUntimedRows:              fullyUntimedRows,
		AssessmentSourceRecords:       meta.AssessmentSourceRecords,
		TimedAssessmentRecords:        meta.TimedAssessmentRecords,
		DetectionBearingSourceRecords: meta.DetectionBearingSourceRecords,
		MinTs:                         meta.MinTs,
		MaxTs:                         meta.MaxTs,
		ObjectTypeCounts:              meta.ObjectTypeCounts,
		SourceObjectTypeCounts:        sourceObjectTypeCounts,
		TimeBasisCounts:               meta.TimeBasisCounts,
		RecordKindCounts:              meta.RecordKindCounts,
		SkippedFiles:                  meta.SkippedFiles,
		Ingestion:                     timeline.CloneIngestionMeta(meta.Ingestion),
		DataVersion:                   snapshot.generation,
		PopulationContext:             h.populationContext(ctx),
	}, nil
}

// handleGetCaseInfo handles the get_case_info tool
func (h *Handler) handleGetCaseInfo(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	result, err := h.buildCaseInfo(ctx)
	if err != nil {
		return toolError("Failed to get fresh case metadata"), nil
	}
	return toolResult(result), nil
}

// handleGetObjectTypeCounts handles the get_object_type_counts tool
func (h *Handler) handleGetObjectTypeCounts(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	counts, err := h.query.GetObjectTypeCountsContext(ctx)
	if err != nil {
		return toolError("Failed to get object type counts", map[string]interface{}{"details": err.Error()}), nil
	}

	// Convert to sorted list for better readability
	type typeCount struct {
		ObjectType string `json:"object_type"`
		Count      int64  `json:"count"`
	}

	result := make([]typeCount, 0, len(counts))
	for objType, count := range counts {
		result = append(result, typeCount{ObjectType: objType, Count: count})
	}

	// Sort by count descending (simple bubble sort for small lists)
	for i := 0; i < len(result)-1; i++ {
		for j := i + 1; j < len(result); j++ {
			if result[i].Count < result[j].Count {
				result[i], result[j] = result[j], result[i]
			}
		}
	}

	return toolResult(map[string]interface{}{
		"counts":             result,
		"total_types":        len(result),
		"count_basis":        "timeline_rows",
		"population_context": h.populationContext(ctx),
	}), nil
}

// handleGetTimeKindCounts handles the get_time_kind_counts tool
func (h *Handler) handleGetTimeKindCounts(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	counts, err := h.query.GetTimeKindCountsContext(ctx)
	if err != nil {
		return toolError("Failed to get time kind counts", map[string]interface{}{"details": err.Error()}), nil
	}

	// Convert to sorted list
	type kindCount struct {
		TimeKind string `json:"time_kind"`
		Count    int64  `json:"count"`
	}

	result := make([]kindCount, 0, len(counts))
	for kind, count := range counts {
		result = append(result, kindCount{TimeKind: kind, Count: count})
	}

	// Sort by count descending
	for i := 0; i < len(result)-1; i++ {
		for j := i + 1; j < len(result); j++ {
			if result[i].Count < result[j].Count {
				result[i], result[j] = result[j], result[i]
			}
		}
	}

	return toolResult(map[string]interface{}{
		"counts":             result,
		"total_kinds":        len(result),
		"count_basis":        "timeline_rows",
		"population_context": h.populationContext(ctx),
	}), nil
}

// registerAggregationTools registers time-bucketing and aggregation tools
func (h *Handler) registerAggregationTools() {
	// get_time_buckets - Time-bucketed event counts
	h.addTool(mcp.NewTool("get_time_buckets",
		mcp.WithDescription("Get timeline-row counts bucketed by time, with population_context warning about incomplete scans. excluded counts the untimed rows and rows dated before 2000-01-01 that no bucket holds."),
		timeBucketArgument(),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
		mcp.WithString("object_type", mcp.Description("Filter by object type")),
	), h.handleGetTimeBuckets)

	// get_buckets_by_type - Time buckets with per-type breakdown
	h.addTool(mcp.NewTool("get_buckets_by_type",
		mcp.WithDescription("Get time-bucketed timeline-row counts grouped by object type, with population_context warning about incomplete scans. excluded counts the untimed rows and rows dated before 2000-01-01 that no bucket holds."),
		timeBucketArgument(),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
	), h.handleGetBucketsByType)

	// get_buckets_by_score - Time buckets with score aggregations
	h.addTool(mcp.NewTool("get_buckets_by_score",
		mcp.WithDescription("Get time-bucketed score aggregations, with population_context warning about incomplete scans. excluded counts the untimed rows and rows dated before 2000-01-01 that no bucket holds."),
		timeBucketArgument(),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
	), h.handleGetBucketsByScore)

	// get_filtered_counts - Object type and time kind counts for a time range
	h.addTool(mcp.NewTool("get_filtered_counts",
		mcp.WithDescription("Get filtered timeline-row facets with population_context explaining incomplete scans and denominator eligibility."),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
	), h.handleGetFilteredCounts)
}

// timeBucketArgument declares the bucket sizes the web API accepts as well.
// Any other value would reach DuckDB's date_trunc, which knows more units.
func timeBucketArgument() mcp.ToolOption {
	return mcp.WithString("bucket", mcp.Description("Bucket size: minute, hour, day, week, month, year (default: hour)"),
		mcp.Enum("minute", "hour", "day", "week", "month", "year"))
}

// handleGetTimeBuckets handles the get_time_buckets tool
func (h *Handler) handleGetTimeBuckets(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	bucket := mcp.ParseString(request, "bucket", "hour")
	from := mcp.ParseString(request, "from", "")
	to := mcp.ParseString(request, "to", "")
	objectType := mcp.ParseString(request, "object_type", "")

	filter := storage.EventsFilter{From: from, To: to, ObjectType: objectType}
	buckets, err := h.query.GetBucketsWithFilterContext(ctx, bucket, filter)
	if err != nil {
		return toolError("Failed to get time buckets", map[string]interface{}{"details": err.Error()}), nil
	}
	excluded, errResult := h.bucketExclusions(ctx, filter)
	if errResult != nil {
		return errResult, nil
	}

	return toolResult(map[string]interface{}{
		"buckets":            buckets,
		"bucket_size":        bucket,
		"total_buckets":      len(buckets),
		"count_basis":        "timeline_rows",
		"excluded":           excluded,
		"population_context": h.populationContext(ctx),
	}), nil
}

// handleGetBucketsByType handles the get_buckets_by_type tool
func (h *Handler) handleGetBucketsByType(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	bucket := mcp.ParseString(request, "bucket", "hour")
	from := mcp.ParseString(request, "from", "")
	to := mcp.ParseString(request, "to", "")

	buckets, err := h.query.GetBucketsByTypeContext(ctx, from, to, bucket, "")
	if err != nil {
		return toolError("Failed to get buckets by type", map[string]interface{}{"details": err.Error()}), nil
	}
	excluded, errResult := h.bucketExclusions(ctx, storage.EventsFilter{From: from, To: to})
	if errResult != nil {
		return errResult, nil
	}

	return toolResult(map[string]interface{}{
		"buckets":            buckets,
		"bucket_size":        bucket,
		"total_buckets":      len(buckets),
		"count_basis":        "timeline_rows",
		"excluded":           excluded,
		"population_context": h.populationContext(ctx),
	}), nil
}

// handleGetBucketsByScore handles the get_buckets_by_score tool
func (h *Handler) handleGetBucketsByScore(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	bucket := mcp.ParseString(request, "bucket", "hour")
	from := mcp.ParseString(request, "from", "")
	to := mcp.ParseString(request, "to", "")

	buckets, err := h.query.GetBucketsByScoreContext(ctx, from, to, bucket, "")
	if err != nil {
		return toolError("Failed to get buckets by score", map[string]interface{}{"details": err.Error()}), nil
	}
	excluded, errResult := h.bucketExclusions(ctx, storage.EventsFilter{From: from, To: to})
	if errResult != nil {
		return errResult, nil
	}

	return toolResult(map[string]interface{}{
		"buckets":            buckets,
		"bucket_size":        bucket,
		"total_buckets":      len(buckets),
		"count_basis":        "timeline_rows",
		"excluded":           excluded,
		"population_context": h.populationContext(ctx),
	}), nil
}

// bucketExclusions counts the rows a bucket tool leaves out for filter:
// untimed rows and rows dated before the storage minimum date. With them the
// bucket totals reconcile with get_filtered_counts for the same range.
func (h *Handler) bucketExclusions(ctx context.Context, filter storage.EventsFilter) (*storage.BucketExclusions, *mcp.CallToolResult) {
	excluded, err := h.query.CountBucketExclusionsContext(ctx, filter)
	if err != nil {
		return nil, toolError("Failed to count rows outside the time buckets", map[string]interface{}{"details": err.Error()})
	}
	return excluded, nil
}

// handleGetFilteredCounts handles the get_filtered_counts tool
func (h *Handler) handleGetFilteredCounts(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	from := mcp.ParseString(request, "from", "")
	to := mcp.ParseString(request, "to", "")

	result, err := h.query.GetFilteredCountsWithFilterContext(ctx, storage.EventsFilter{From: from, To: to})
	if err != nil {
		return toolError("Failed to get filtered counts", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(struct {
		*storage.FilteredCountsResult
		CountBasis        string            `json:"count_basis"`
		PopulationContext populationContext `json:"population_context"`
	}{
		FilteredCountsResult: result,
		CountBasis:           "timeline_rows",
		PopulationContext:    h.populationContext(ctx),
	}), nil
}
