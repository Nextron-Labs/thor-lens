package mcp

import (
	"context"
	"fmt"
	"strings"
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
	ListBounds                    caseInfoListBounds      `json:"list_bounds"`
}

// get_case_info is the first call of an investigation, so it stays small in
// any case: the lists that grow with the number of scans, sources or input
// files are cut to their first entries, and list_bounds reports every total.
const (
	maxCaseInfoScans = 20 // ingestion.scans and ingestion.sources, about 800 and 150 bytes per entry
	maxCaseInfoNames = 50 // hostnames, source_files and skipped_files
)

// caseInfoListBounds reports how much of each growing list get_case_info
// returned.
type caseInfoListBounds struct {
	Truncated        bool              `json:"truncated"`
	Hostnames        caseInfoListCount `json:"hostnames"`
	SourceFiles      caseInfoListCount `json:"source_files"`
	SkippedFiles     caseInfoListCount `json:"skipped_files"`
	IngestionScans   caseInfoListCount `json:"ingestion_scans"`
	IngestionSources caseInfoListCount `json:"ingestion_sources"`
	Hint             string            `json:"hint,omitempty"`
}

type caseInfoListCount struct {
	Returned int `json:"returned"`
	Total    int `json:"total"`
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
		respectExclusionsArgument(),
	), h.handleGetObjectTypeCounts)

	// get_time_kind_counts - Get event counts by time_kind
	h.addTool(mcp.NewTool("get_time_kind_counts",
		mcp.WithDescription("Get timeline-row counts grouped by time_kind, with population_context explaining incomplete scans and denominator eligibility."),
		respectExclusionsArgument(),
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
		sourceRecords = meta.InputLines - meta.BlankLines
	}
	timelineTimedRows := meta.TimelineTimedRows
	fullyUntimedRows := meta.FullyUntimedRows
	if timelineTimedRows == 0 && meta.ObservationOnlyRows == 0 && fullyUntimedRows == 0 && meta.TimelineRows > 0 {
		timelineTimedRows = meta.TimelineRows - meta.UntimedRows
		fullyUntimedRows = meta.UntimedRows
	}
	sourceObjectTypeCounts := meta.SourceObjectTypeCounts
	info := CaseInfoResponse{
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
	}
	info.ListBounds = boundCaseInfoLists(&info)
	return info, nil
}

// boundCaseInfoLists cuts the growing lists of info to their first entries and
// reports the total of each.
func boundCaseInfoLists(info *CaseInfoResponse) caseInfoListBounds {
	var bounds caseInfoListBounds
	// An import also names every source file in source_file.
	if len(info.SourceFiles) > maxCaseInfoNames && info.SourceFile == strings.Join(info.SourceFiles, ", ") {
		info.SourceFile = strings.Join(info.SourceFiles[:maxCaseInfoNames], ", ") +
			fmt.Sprintf(" and %d more", len(info.SourceFiles)-maxCaseInfoNames)
	}
	info.Hostnames, bounds.Hostnames = firstCaseInfoEntries(info.Hostnames, maxCaseInfoNames)
	info.SourceFiles, bounds.SourceFiles = firstCaseInfoEntries(info.SourceFiles, maxCaseInfoNames)
	info.SkippedFiles, bounds.SkippedFiles = firstCaseInfoEntries(info.SkippedFiles, maxCaseInfoNames)
	if info.Ingestion != nil {
		info.Ingestion.Scans, bounds.IngestionScans = firstCaseInfoEntries(info.Ingestion.Scans, maxCaseInfoScans)
		info.Ingestion.Sources, bounds.IngestionSources = firstCaseInfoEntries(info.Ingestion.Sources, maxCaseInfoScans)
	}
	for _, count := range []caseInfoListCount{bounds.Hostnames, bounds.SourceFiles, bounds.SkippedFiles, bounds.IngestionScans, bounds.IngestionSources} {
		bounds.Truncated = bounds.Truncated || count.Returned < count.Total
	}
	if bounds.Truncated {
		bounds.Hint = "Lists are cut to their first entries; list_bounds gives each total. Use list_scans (hostname, scan_id, states, population_eligible, limit, offset) to page through every scan and its hostname."
	}
	return bounds
}

func firstCaseInfoEntries[T any](values []T, limit int) ([]T, caseInfoListCount) {
	count := caseInfoListCount{Returned: len(values), Total: len(values)}
	if len(values) > limit {
		values = values[:limit]
		count.Returned = limit
	}
	return values, count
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
	patterns, errResult := h.readExclusionPatterns(request)
	if errResult != nil {
		return errResult, nil
	}
	counts, err := h.query.GetObjectTypeCountsContext(ctx, patterns)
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
		"exclusions_applied": len(patterns) > 0,
		"population_context": h.populationContext(ctx),
	}), nil
}

// handleGetTimeKindCounts handles the get_time_kind_counts tool
func (h *Handler) handleGetTimeKindCounts(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	patterns, errResult := h.readExclusionPatterns(request)
	if errResult != nil {
		return errResult, nil
	}
	counts, err := h.query.GetTimeKindCountsContext(ctx, patterns)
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
		"exclusions_applied": len(patterns) > 0,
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
		respectExclusionsArgument(),
	), h.handleGetTimeBuckets)

	// get_buckets_by_type - Time buckets with per-type breakdown
	h.addTool(mcp.NewTool("get_buckets_by_type",
		mcp.WithDescription("Get time-bucketed timeline-row counts grouped by object type, with population_context warning about incomplete scans. excluded counts the untimed rows and rows dated before 2000-01-01 that no bucket holds."),
		timeBucketArgument(),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
		respectExclusionsArgument(),
	), h.handleGetBucketsByType)

	// get_buckets_by_score - Time buckets with score aggregations
	h.addTool(mcp.NewTool("get_buckets_by_score",
		mcp.WithDescription("Get time-bucketed score aggregations, with population_context warning about incomplete scans. excluded counts the untimed rows and rows dated before 2000-01-01 that no bucket holds."),
		timeBucketArgument(),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
		respectExclusionsArgument(),
	), h.handleGetBucketsByScore)

	// get_filtered_counts - Object type and time kind counts for a time range
	h.addTool(mcp.NewTool("get_filtered_counts",
		mcp.WithDescription("Get filtered timeline-row facets with population_context explaining incomplete scans and denominator eligibility."),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
		respectExclusionsArgument(),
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
	patterns, errResult := h.readExclusionPatterns(request)
	if errResult != nil {
		return errResult, nil
	}

	filter := storage.EventsFilter{From: from, To: to, ObjectType: objectType, ExclusionPatterns: patterns}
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
		"exclusions_applied": len(patterns) > 0,
		"population_context": h.populationContext(ctx),
	}), nil
}

// handleGetBucketsByType handles the get_buckets_by_type tool
func (h *Handler) handleGetBucketsByType(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	bucket := mcp.ParseString(request, "bucket", "hour")
	from := mcp.ParseString(request, "from", "")
	to := mcp.ParseString(request, "to", "")
	patterns, errResult := h.readExclusionPatterns(request)
	if errResult != nil {
		return errResult, nil
	}

	filter := storage.EventsFilter{From: from, To: to, ExclusionPatterns: patterns}
	buckets, err := h.query.GetBucketsByTypeWithFilterContext(ctx, bucket, filter)
	if err != nil {
		return toolError("Failed to get buckets by type", map[string]interface{}{"details": err.Error()}), nil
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
		"exclusions_applied": len(patterns) > 0,
		"population_context": h.populationContext(ctx),
	}), nil
}

// handleGetBucketsByScore handles the get_buckets_by_score tool
func (h *Handler) handleGetBucketsByScore(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	bucket := mcp.ParseString(request, "bucket", "hour")
	from := mcp.ParseString(request, "from", "")
	to := mcp.ParseString(request, "to", "")
	patterns, errResult := h.readExclusionPatterns(request)
	if errResult != nil {
		return errResult, nil
	}

	filter := storage.EventsFilter{From: from, To: to, ExclusionPatterns: patterns}
	buckets, err := h.query.GetBucketsByScoreWithFilterContext(ctx, bucket, filter)
	if err != nil {
		return toolError("Failed to get buckets by score", map[string]interface{}{"details": err.Error()}), nil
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
		"exclusions_applied": len(patterns) > 0,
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
	patterns, errResult := h.readExclusionPatterns(request)
	if errResult != nil {
		return errResult, nil
	}

	result, err := h.query.GetFilteredCountsWithFilterContext(ctx, storage.EventsFilter{From: from, To: to, ExclusionPatterns: patterns})
	if err != nil {
		return toolError("Failed to get filtered counts", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(struct {
		*storage.FilteredCountsResult
		CountBasis        string            `json:"count_basis"`
		ExclusionsApplied bool              `json:"exclusions_applied"`
		PopulationContext populationContext `json:"population_context"`
	}{
		FilteredCountsResult: result,
		CountBasis:           "timeline_rows",
		ExclusionsApplied:    len(patterns) > 0,
		PopulationContext:    h.populationContext(ctx),
	}), nil
}
