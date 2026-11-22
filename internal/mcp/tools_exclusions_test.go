package mcp

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// Adding a pattern that is already saved changes nothing. The reply names the
// saved filter's ID and says that this call did not create it, so a client
// does not remove the existing filter to undo its own no-op.
func TestAddExclusionFilterReportsAnExistingFilter(t *testing.T) {
	handler := newContractHandler(t)
	add := func(arguments map[string]any, want map[string]any) map[string]any {
		t.Helper()
		result := dispatchTool(t, handler, "add_exclusion_filter", arguments)
		if result.IsError || result.RPCError != "" {
			t.Fatalf("add_exclusion_filter %v failed: %#v", arguments, result)
		}
		decoded := decodeJSONObject(t, result.Text)
		assertJSONSubset(t, "add_exclusion_filter", decoded, want)
		return decoded
	}

	first := add(map[string]any{"pattern": "*.tmp"}, map[string]any{
		"success": true, "pattern": "*.tmp", "filter_type": "entity", "created": true,
	})
	add(map[string]any{"pattern": "*.log", "filter_type": "path"}, map[string]any{"created": true})
	add(map[string]any{"pattern": "*.tmp", "filter_type": "path"}, map[string]any{
		"success": true, "id": first["id"], "pattern": "*.tmp", "created": false,
	})

	listed := decodeJSONObject(t, dispatchTool(t, handler, "list_exclusion_filters", nil).Text)
	assertJSONSubset(t, "list_exclusion_filters", listed, map[string]any{"count": 2.0})
}

// A pattern hides every event whose entity, title, or raw object contains it,
// ignoring case. There are no wildcards, so '*.tmp' hides no .tmp file, and a
// short folder name such as 'System32' also hides a score-90 finding in it.
// The add reply counts the timeline rows the pattern hides, out of all rows,
// and their highest score, so the caller sees what it just took out of view.
func TestAddExclusionFilterReportsTheRowsItHides(t *testing.T) {
	auditLines := []string{
		`{"id":"backdoor","object":{"type":"file","path":"C:\\Windows\\System32\\backdoor.dll"},"timestamps":{"MODIFIED":"2026-01-08T14:00:00Z"},"reasons":[{"signature":{"score":90}}],"references":null}`,
		`{"id":"kernel32","object":{"type":"file","path":"C:\\Windows\\System32\\kernel32.dll"},"timestamps":{"MODIFIED":"2026-01-08T14:01:00Z"},"reasons":null,"references":null}`,
		`{"id":"notepad","object":{"type":"file","path":"C:\\WINDOWS\\system32\\notepad.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:02:00Z"},"reasons":[{"signature":{"score":20}}],"references":null}`,
		`{"id":"evil","object":{"type":"file","path":"C:\\Temp\\evil.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:03:00Z"},"reasons":[{"signature":{"score":80}}],"references":null}`,
		`{"id":"burst-1","object":{"type":"file","path":"C:\\Temp\\burst-1.tmp"},"timestamps":{"MODIFIED":"2026-01-08T14:04:00Z"},"reasons":null,"references":null}`,
		`{"id":"burst-2","object":{"type":"file","path":"C:\\Temp\\burst-2.tmp"},"timestamps":{"MODIFIED":"2026-01-08T14:05:00Z"},"reasons":[{"signature":{"score":5}}],"references":null}`,
	}
	handler := newContractHandlerFromContent(t, strings.Join(auditLines, "\n")+"\n", "")
	visibleIDs := func(t *testing.T) []string {
		t.Helper()
		var page struct {
			Events []EventResponse `json:"events"`
		}
		result := dispatchTool(t, handler, "search_events", map[string]any{"limit": 100})
		if result.IsError || result.RPCError != "" {
			t.Fatalf("search_events failed: %#v", result)
		}
		if err := json.Unmarshal([]byte(result.Text), &page); err != nil {
			t.Fatalf("decode search_events: %v", err)
		}
		ids := objectIDs(page.Events)
		sort.Strings(ids)
		return ids
	}
	all := []string{"backdoor", "burst-1", "burst-2", "evil", "kernel32", "notepad"}
	if got := visibleIDs(t); !reflect.DeepEqual(got, all) {
		t.Fatalf("search_events without filters = %v, want %v", got, all)
	}

	tests := []struct {
		pattern        string
		visible        []string
		hiddenMaxScore any // nil: nothing is hidden, so there is no highest score
	}{
		{"*.tmp", all, nil},
		{".TMP", []string{"backdoor", "evil", "kernel32", "notepad"}, 5.0},
		{"System32", []string{"burst-1", "burst-2", "evil"}, 90.0},
	}
	for _, test := range tests {
		t.Run(test.pattern, func(t *testing.T) {
			// System32 hides a score-90 row, which needs confirm.
			result := dispatchTool(t, handler, "add_exclusion_filter", map[string]any{"pattern": test.pattern, "confirm": true})
			if result.IsError || result.RPCError != "" {
				t.Fatalf("add_exclusion_filter failed: %#v", result)
			}
			added := decodeJSONObject(t, result.Text)
			t.Cleanup(func() {
				removed := dispatchTool(t, handler, "remove_exclusion_filter", map[string]any{"id": added["id"]})
				if removed.IsError || removed.RPCError != "" {
					t.Fatalf("remove_exclusion_filter failed: %#v", removed)
				}
			})

			// The count must agree with what the saved filter really hides.
			if got := visibleIDs(t); !reflect.DeepEqual(got, test.visible) {
				t.Errorf("search_events with %q = %v, want %v", test.pattern, got, test.visible)
			}
			assertJSONSubset(t, "add_exclusion_filter", added, map[string]any{
				"created":       true,
				"hidden_events": float64(len(all) - len(test.visible)),
				"total_events":  float64(len(all)),
				"count_basis":   "timeline_rows",
			})
			if maxScore, present := added["hidden_max_score"]; !present || !reflect.DeepEqual(maxScore, test.hiddenMaxScore) {
				t.Errorf("hidden_max_score = %#v (present %v), want %#v", maxScore, present, test.hiddenMaxScore)
			}
		})
	}
}

// The tool description is all an agent reads before it hides case evidence,
// so it must not suggest glob wildcards and must say how a pattern matches.
func TestAddExclusionFilterDescriptionMatchesTheMatching(t *testing.T) {
	handler := newContractHandler(t)
	tool := handler.server.GetTool("add_exclusion_filter").Tool
	texts := []string{tool.Description}
	for name, property := range tool.InputSchema.Properties {
		schema, _ := property.(map[string]any)
		description, _ := schema["description"].(string)
		texts = append(texts, name+": "+description)
	}
	described := strings.Join(texts, "\n")
	if strings.Contains(described, "*.") {
		t.Errorf("add_exclusion_filter suggests a wildcard pattern, which matches only itself:\n%s", described)
	}
	for _, want := range []string{"case-insensitive substring", "entity", "title", "raw object"} {
		if !strings.Contains(described, want) {
			t.Errorf("add_exclusion_filter does not mention %q:\n%s", want, described)
		}
	}
}

// Both exclusion tool descriptions say which read tools still return hidden
// events. find_related_events applies the saved filters to its entity and
// temporal matches but never to its reference matches, and
// get_bookmarked_events lists timeline rows like the other read tools; the
// exact lookups, get_log_line_neighborhood and get_process_tree ignore the
// filters, so they take no respect_exclusions argument.
func TestExclusionToolDescriptionsNameTheReadsThatIgnoreTheFilters(t *testing.T) {
	handler := newContractHandler(t)
	declaresRespectExclusions := func(name string) bool {
		_, declared := handler.server.GetTool(name).Tool.InputSchema.Properties["respect_exclusions"]
		return declared
	}
	for _, name := range []string{"find_related_events", "get_bookmarked_events"} {
		if !declaresRespectExclusions(name) {
			t.Errorf("%s takes no respect_exclusions argument; the descriptions say it applies the saved filters", name)
		}
	}
	for _, name := range []string{"get_event", "get_events_by_ids", "get_log_line_neighborhood", "get_process_tree"} {
		if declaresRespectExclusions(name) {
			t.Errorf("%s takes respect_exclusions; the descriptions say it ignores the saved filters", name)
		}
	}
	for _, name := range []string{"list_exclusion_filters", "add_exclusion_filter"} {
		description := handler.server.GetTool(name).Tool.Description
		for _, want := range []string{
			"find_related_events for its entity and temporal matches",
			"exact lookups by event ID, find_related_events' reference matches, get_log_line_neighborhood and get_process_tree",
		} {
			if !strings.Contains(description, want) {
				t.Errorf("%s does not say %q:\n%s", name, want, description)
			}
		}
		if strings.Contains(description, "get_bookmarked_events") {
			t.Errorf("%s names get_bookmarked_events, which applies the saved filters like the other read tools:\n%s", name, description)
		}
	}
}
