package mcp

import (
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// timeBoundArguments reads the from and to arguments of a tool that reads the
// events of a time range. Each is empty or a time that
// storage.ParseQueryTimeBound accepts, as for the web API: the query fails for
// a time outside the storable range.
func timeBoundArguments(request mcp.CallToolRequest) (from, to string, errResult *mcp.CallToolResult) {
	from = mcp.ParseString(request, "from", "")
	to = mcp.ParseString(request, "to", "")
	if errResult := timeBoundArgument("from", from); errResult != nil {
		return "", "", errResult
	}
	if errResult := timeBoundArgument("to", to); errResult != nil {
		return "", "", errResult
	}
	return from, to, nil
}

// timeBoundArgument checks value, the time argument called name, as
// timeBoundArguments does.
func timeBoundArgument(name, value string) *mcp.CallToolResult {
	if value == "" {
		return nil
	}
	if _, err := storage.ParseQueryTimeBound(name, value); err != nil {
		return toolError(err.Error(), map[string]interface{}{"argument": name})
	}
	return nil
}
