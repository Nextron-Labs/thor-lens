package mcp

import (
	"context"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
)

// CaseInfoResponse contains case metadata for API responses
type CaseInfoResponse struct {
	CaseName          string           `json:"case_name"`
	SourceFile        string           `json:"source_file"`
	ImportTime        time.Time        `json:"import_time"`
	ToolVersion       string           `json:"tool_version"`
	InputLines        int64            `json:"input_lines"`
	NormalizedLines   int64            `json:"normalized_lines,omitempty"`
	FallbackLines     int64            `json:"fallback_lines,omitempty"`
	ParseErrors       int64            `json:"parse_errors"`
	TimestampErrors   int64            `json:"timestamp_errors,omitempty"`
	ImportDiagnostics int64            `json:"import_diagnostics,omitempty"`
	ParseErrorReport  string           `json:"parse_error_report,omitempty"`
	TimelineRows      int64            `json:"timeline_rows"`
	UntimedRows       int64            `json:"untimed_rows,omitempty"`
	MinTs             *time.Time       `json:"min_ts,omitempty"`
	MaxTs             *time.Time       `json:"max_ts,omitempty"`
	ObjectTypeCounts  map[string]int64 `json:"object_type_counts"`
	SkippedFiles      []string         `json:"skipped_files,omitempty"`
}

// registerCaseInfoTools registers case information tools
func (h *Handler) registerCaseInfoTools() {
	// get_case_info - Get case metadata
	h.server.AddTool(mcp.NewTool("get_case_info",
		mcp.WithDescription("Get case metadata including name, source file, time range, and event counts by object type."),
	), h.handleGetCaseInfo)

	// get_object_type_counts - Get event counts by object type
	h.server.AddTool(mcp.NewTool("get_object_type_counts",
		mcp.WithDescription("Get event counts grouped by object type. Useful for understanding the data composition."),
	), h.handleGetObjectTypeCounts)

	// get_time_kind_counts - Get event counts by time_kind
	h.server.AddTool(mcp.NewTool("get_time_kind_counts",
		mcp.WithDescription("Get event counts grouped by time_kind (CREATED, MODIFIED, ACCESSED, etc.)."),
	), h.handleGetTimeKindCounts)
}

// buildCaseInfo creates a CaseInfoResponse from the loaded metadata
func (h *Handler) buildCaseInfo() CaseInfoResponse {
	return CaseInfoResponse{
		CaseName:          h.meta.CaseName,
		SourceFile:        h.meta.SourceFile,
		ImportTime:        h.meta.ImportTime,
		ToolVersion:       h.meta.ToolVersion,
		InputLines:        h.meta.InputLines,
		NormalizedLines:   h.meta.NormalizedLines,
		FallbackLines:     h.meta.FallbackLines,
		ParseErrors:       h.meta.ParseErrors,
		TimestampErrors:   h.meta.TimestampErrors,
		ImportDiagnostics: h.meta.ImportDiagnostics,
		ParseErrorReport:  h.meta.ParseErrorReport,
		TimelineRows:      h.meta.TimelineRows,
		UntimedRows:       h.meta.UntimedRows,
		MinTs:             h.meta.MinTs,
		MaxTs:             h.meta.MaxTs,
		ObjectTypeCounts:  h.meta.ObjectTypeCounts,
		SkippedFiles:      h.meta.SkippedFiles,
	}
}

// handleGetCaseInfo handles the get_case_info tool
func (h *Handler) handleGetCaseInfo(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return toolResult(h.buildCaseInfo()), nil
}

// handleGetObjectTypeCounts handles the get_object_type_counts tool
func (h *Handler) handleGetObjectTypeCounts(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	counts, err := h.query.GetObjectTypeCounts()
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
		"counts":      result,
		"total_types": len(result),
	}), nil
}

// handleGetTimeKindCounts handles the get_time_kind_counts tool
func (h *Handler) handleGetTimeKindCounts(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	counts, err := h.query.GetTimeKindCounts()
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
		"counts":      result,
		"total_kinds": len(result),
	}), nil
}

// registerAggregationTools registers time-bucketing and aggregation tools
func (h *Handler) registerAggregationTools() {
	// get_time_buckets - Time-bucketed event counts
	h.server.AddTool(mcp.NewTool("get_time_buckets",
		mcp.WithDescription("Get event counts bucketed by time. Useful for understanding activity patterns over time."),
		mcp.WithString("bucket", mcp.Description("Bucket size: minute, hour, day, week, month (default: hour)")),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
		mcp.WithString("object_type", mcp.Description("Filter by object type")),
	), h.handleGetTimeBuckets)

	// get_buckets_by_type - Time buckets with per-type breakdown
	h.server.AddTool(mcp.NewTool("get_buckets_by_type",
		mcp.WithDescription("Get time-bucketed event counts grouped by object type. Shows activity composition over time."),
		mcp.WithString("bucket", mcp.Description("Bucket size: minute, hour, day, week, month (default: hour)")),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
	), h.handleGetBucketsByType)

	// get_buckets_by_score - Time buckets with score aggregations
	h.server.AddTool(mcp.NewTool("get_buckets_by_score",
		mcp.WithDescription("Get time-bucketed score aggregations. Shows when suspicious activity peaked."),
		mcp.WithString("bucket", mcp.Description("Bucket size: minute, hour, day, week, month (default: hour)")),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
	), h.handleGetBucketsByScore)

	// get_filtered_counts - Object type and time kind counts for a time range
	h.server.AddTool(mcp.NewTool("get_filtered_counts",
		mcp.WithDescription("Get object type and time kind counts filtered by time range."),
		mcp.WithString("from", mcp.Description("Start timestamp (ISO 8601)")),
		mcp.WithString("to", mcp.Description("End timestamp (ISO 8601)")),
	), h.handleGetFilteredCounts)
}

// handleGetTimeBuckets handles the get_time_buckets tool
func (h *Handler) handleGetTimeBuckets(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	bucket := mcp.ParseString(request, "bucket", "hour")
	from := mcp.ParseString(request, "from", "")
	to := mcp.ParseString(request, "to", "")
	objectType := mcp.ParseString(request, "object_type", "")

	buckets, err := h.query.GetBuckets(from, to, bucket, objectType, "")
	if err != nil {
		return toolError("Failed to get time buckets", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(map[string]interface{}{
		"buckets":       buckets,
		"bucket_size":   bucket,
		"total_buckets": len(buckets),
	}), nil
}

// handleGetBucketsByType handles the get_buckets_by_type tool
func (h *Handler) handleGetBucketsByType(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	bucket := mcp.ParseString(request, "bucket", "hour")
	from := mcp.ParseString(request, "from", "")
	to := mcp.ParseString(request, "to", "")

	buckets, err := h.query.GetBucketsByType(from, to, bucket, "")
	if err != nil {
		return toolError("Failed to get buckets by type", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(map[string]interface{}{
		"buckets":       buckets,
		"bucket_size":   bucket,
		"total_buckets": len(buckets),
	}), nil
}

// handleGetBucketsByScore handles the get_buckets_by_score tool
func (h *Handler) handleGetBucketsByScore(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	bucket := mcp.ParseString(request, "bucket", "hour")
	from := mcp.ParseString(request, "from", "")
	to := mcp.ParseString(request, "to", "")

	buckets, err := h.query.GetBucketsByScore(from, to, bucket, "")
	if err != nil {
		return toolError("Failed to get buckets by score", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(map[string]interface{}{
		"buckets":       buckets,
		"bucket_size":   bucket,
		"total_buckets": len(buckets),
	}), nil
}

// handleGetFilteredCounts handles the get_filtered_counts tool
func (h *Handler) handleGetFilteredCounts(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	from := mcp.ParseString(request, "from", "")
	to := mcp.ParseString(request, "to", "")

	result, err := h.query.GetFilteredCounts(from, to, "", "")
	if err != nil {
		return toolError("Failed to get filtered counts", map[string]interface{}{"details": err.Error()}), nil
	}

	return toolResult(result), nil
}
