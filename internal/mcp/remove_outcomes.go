package mcp

import "github.com/mark3labs/mcp-go/mcp"

// removeResult is the reply of a remove tool. A removal that found nothing to
// remove is not a tool error, but it is not reported as a success either:
// success and removed are false, status is "unchanged", and the message says
// why nothing changed. The remove tools do not check the event ID: a member or
// annotation stored under a malformed ID by an older version stays removable.
func removeResult(removed bool, removedMessage, unchangedMessage string, response map[string]interface{}) *mcp.CallToolResult {
	response["success"] = removed
	response["removed"] = removed
	response["status"] = "removed"
	response["message"] = removedMessage
	if !removed {
		response["status"] = itemUnchanged
		response["message"] = unchangedMessage
	}
	return toolResult(response)
}
