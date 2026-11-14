package mcp

import "github.com/mark3labs/mcp-go/mcp"

// listPagingArguments declares the limit and offset arguments of the list
// tools that read an annotation list in one piece: list_tags,
// list_selections, get_selection_events and list_bookmarks.
func listPagingArguments() []mcp.ToolOption {
	return []mcp.ToolOption{
		mcp.WithNumber("limit", mcp.Description("Maximum entries to return (default 100, max 500)"), integerArgument(), mcp.Min(1), mcp.Max(MaxLimit)),
		mcp.WithNumber("offset", mcp.Description("Pagination offset (default 0)"), integerArgument(), mcp.Min(0)),
	}
}

// pageList returns the entries of items that a call's limit and offset
// select, and the paging fields of its reply: count, total, offset, limit,
// has_more and, while has_more is true, next_offset. items must be in a stable
// order, so that consecutive pages neither repeat nor skip an entry.
func pageList[T any](request mcp.CallToolRequest, items []T) ([]T, map[string]interface{}, *mcp.CallToolResult) {
	limit, errResult := parsePositiveBoundedArgument(request, "limit", DefaultLimit, MaxLimit)
	if errResult != nil {
		return nil, nil, errResult
	}
	offset := mcp.ParseInt(request, "offset", 0)
	if offset < 0 {
		return nil, nil, toolError("offset must be zero or greater")
	}
	start := min(offset, len(items))
	end := min(start+limit, len(items))
	page := items[start:end]
	if page == nil {
		page = []T{}
	}
	fields := map[string]interface{}{
		"count":    len(page),
		"total":    len(items),
		"offset":   offset,
		"limit":    limit,
		"has_more": end < len(items),
	}
	if end < len(items) {
		fields["next_offset"] = end
	}
	return page, fields, nil
}
