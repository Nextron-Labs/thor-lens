package mcp

import (
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// timeBoundArguments reads the from and to arguments of a tool that reads the
// events of a time range. Each is empty or a time that
// storage.ParseQueryTimeBound accepts, and from is not after to, as for the
// web API: the query fails for a time outside the storable range, and a
// reversed range reads nothing.
func timeBoundArguments(request mcp.CallToolRequest) (from, to string, errResult *mcp.CallToolResult) {
	from = mcp.ParseString(request, "from", "")
	to = mcp.ParseString(request, "to", "")
	fromTime, errResult := parseTimeBoundArgument("from", from)
	if errResult != nil {
		return "", "", errResult
	}
	toTime, errResult := parseTimeBoundArgument("to", to)
	if errResult != nil {
		return "", "", errResult
	}
	if from != "" && to != "" && fromTime.After(toTime) {
		return "", "", toolError("from must be before or equal to to", map[string]interface{}{"from": from, "to": to})
	}
	return from, to, nil
}

// timeBoundArgument checks value, the time argument called name, as
// timeBoundArguments does.
func timeBoundArgument(name, value string) *mcp.CallToolResult {
	_, errResult := parseTimeBoundArgument(name, value)
	return errResult
}

// parseTimeBoundArgument parses value, the time argument called name; an
// empty value is the zero time.
func parseTimeBoundArgument(name, value string) (time.Time, *mcp.CallToolResult) {
	if value == "" {
		return time.Time{}, nil
	}
	parsed, err := storage.ParseQueryTimeBound(name, value)
	if err != nil {
		return time.Time{}, toolError(err.Error(), map[string]interface{}{"argument": name})
	}
	return parsed, nil
}
