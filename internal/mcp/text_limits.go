package mcp

import (
	"errors"
	"fmt"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// normalizeTextArgument applies a storage text rule, such as
// storage.NormalizeTag, that the web API applies too, to the value of
// argument. It returns the trimmed value, or the tool error that names the
// argument and its limit.
func normalizeTextArgument(argument, value string, normalize func(string) (string, error)) (string, *mcp.CallToolResult) {
	normalized, err := normalize(value)
	var limit *storage.InputLimitError
	switch {
	case err == nil:
		return normalized, nil
	case !errors.As(err, &limit):
		return "", toolError(err.Error(), map[string]interface{}{"argument": argument})
	case limit.Bytes == 0:
		return "", toolError(argument + " is required")
	}
	return "", toolError(
		fmt.Sprintf("%s must be at most %d bytes after surrounding blanks are trimmed; it has %d", argument, limit.MaxBytes, limit.Bytes),
		map[string]interface{}{"argument": argument, "max_bytes": limit.MaxBytes, "bytes": limit.Bytes},
	)
}
