package mcp

import (
	"strings"
	"testing"
)

// A text argument over its limit is refused with an error that names the
// argument, the limit and the length, so that an agent can shorten it.
// TestMCPTagLimitsMatchHTTPAPI in internal/server checks every limit against
// the web API.
func TestTextLimitErrorsNameTheArgument(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	overLimit := " " + strings.Repeat("t", 65) + " "

	for _, test := range []struct {
		tool      string
		arguments map[string]any
		argument  string
	}{
		{"add_tag", map[string]any{"event_id": fileID, "tag": overLimit}, "tag"},
		{"apply_agent_annotation_bundle", map[string]any{"event_id": fileID, "tags": []any{"short", overLimit}, "comment": "c"}, "tags[1]"},
	} {
		result := dispatchTool(t, handler, test.tool, test.arguments)
		if !result.IsError {
			t.Fatalf("%s with a 65-byte tag succeeded: %s", test.tool, result.Text)
		}
		assertJSONSubset(t, test.tool, decodeJSONObject(t, result.Text), map[string]any{
			"error":    test.argument + " must be at most 64 bytes after surrounding blanks are trimmed; it has 65",
			"argument": test.argument, "max_bytes": 64.0, "bytes": 65.0,
		})
	}

	if result := dispatchTool(t, handler, "apply_agent_annotation_bundle", map[string]any{
		"event_id": fileID, "tags": []any{"short", "  "}, "comment": "c",
	}); !result.IsError || !strings.Contains(result.Text, `"tags[1] is required"`) {
		t.Errorf("bundle with a blank tag = %#v, want the error tags[1] is required", result)
	}
}

// A tag made of dots only is refused, as by the web API: the web route that
// removes a tag from one event cannot address it.
func TestDotOnlyTagsAreRefused(t *testing.T) {
	handler := newContractHandler(t)
	fileID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	for _, test := range []struct {
		tool      string
		arguments map[string]any
		argument  string
	}{
		{"add_tag", map[string]any{"event_id": fileID, "tag": ".."}, "tag"},
		{"bulk_add_tag", map[string]any{"event_ids": []any{fileID}, "tag": " . "}, "tag"},
		{"apply_agent_annotation_bundle", map[string]any{"event_id": fileID, "tags": []any{"short", "..."}, "comment": "c"}, "tags[1]"},
	} {
		result := dispatchTool(t, handler, test.tool, test.arguments)
		if !result.IsError {
			t.Fatalf("%s with a dot-only tag succeeded: %s", test.tool, result.Text)
		}
		assertJSONSubset(t, test.tool, decodeJSONObject(t, result.Text), map[string]any{
			"error": "tag must not consist only of dots", "argument": test.argument,
		})
	}
}
