package mcp

import (
	"time"

	"github.com/NextronSystems/thor-lens/internal/config"
	"github.com/mark3labs/mcp-go/mcp"
)

const (
	windowAll     = "all"
	windowAnalyst = "analyst"
)

// analystWindowInfo is the analyst's Timeline window as get_case_info
// reports it.
type analystWindowInfo struct {
	MinDate    string `json:"min_date"`
	MaxDate    string `json:"max_date"`
	FutureDays int    `json:"future_days"`
	Note       string `json:"note"`
}

// analystWindow returns the date window of the analyst's Timeline settings at
// now, repaired as the web UI reads them.
func (h *Handler) analystWindow(now time.Time) analystWindowInfo {
	settings := config.RepairUIConfig(config.LoadUIConfig(h.caseDir), now)
	minDate, maxDate := settings.TimelineWindow(now)
	return analystWindowInfo{
		MinDate:    minDate,
		MaxDate:    maxDate,
		FutureDays: settings.TimelineFutureDays,
		Note: "The web UI's default Timeline view shows the untimed rows and the rows dated from min_date to max_date (today plus future_days); " +
			"a search, a tag or annotation filter and some other filters drop the window. An empty date is no bound. " +
			"Count and bucket tools apply this window with window \"analyst\" and count every row by default. min_ts and max_ts bound the data.",
	}
}

// countWindowArgument declares the window argument of the count and bucket
// tools.
func countWindowArgument() mcp.ToolOption {
	return mcp.WithString("window",
		mcp.Description(`Date window: "all" (default) counts every row; "analyst" counts only the untimed rows and the rows dated inside the analyst's Timeline window (get_case_info analyst_window), as the web UI's default view does`),
		mcp.Enum(windowAll, windowAnalyst))
}

// countWindow returns the date window of a call's window argument: none for
// all, the analyst's for analyst.
func (h *Handler) countWindow(request mcp.CallToolRequest) (minDate, maxDate string, errResult *mcp.CallToolResult) {
	switch mcp.ParseString(request, "window", windowAll) {
	case windowAll:
		return "", "", nil
	case windowAnalyst:
		window := h.analystWindow(time.Now())
		return window.MinDate, window.MaxDate, nil
	default:
		return "", "", toolError(`window must be "all" or "analyst"`, map[string]interface{}{"argument": "window"})
	}
}
