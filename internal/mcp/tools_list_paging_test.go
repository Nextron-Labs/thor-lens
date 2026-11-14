package mcp

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// listPage is the reply of a paged list tool.
type listPage struct {
	Tags []struct {
		Tag string `json:"tag"`
	} `json:"tags"`
	Selections []struct {
		Name string `json:"name"`
	} `json:"selections"`
	EventIDs   []string `json:"event_ids"`
	Count      int      `json:"count"`
	Total      int      `json:"total"`
	HasMore    bool     `json:"has_more"`
	NextOffset *int     `json:"next_offset"`
}

func (page listPage) entries() []string {
	entries := append([]string(nil), page.EventIDs...)
	for _, tag := range page.Tags {
		entries = append(entries, tag.Tag)
	}
	for _, selection := range page.Selections {
		entries = append(entries, selection.Name)
	}
	return entries
}

// The list tools returned every entry at once and failed past the 256 KiB
// result bound: a selection of 15,000 events could not be read at all. They
// now page like the event lists. A call without limit or offset gets the
// first 100 entries and has_more, not an error.
func TestListToolsPageLargeLists(t *testing.T) {
	handler := newContractHandler(t)
	const listed = 130
	const selected = 15000
	for i := range listed {
		eventID := fmt.Sprintf("%016x", i+1)
		if err := handler.annotations.AddTag(eventID, fmt.Sprintf("tag-%03d", i), storage.AnnotationCategoryAgent); err != nil {
			t.Fatal(err)
		}
		if _, err := handler.annotations.CreateSelection(fmt.Sprintf("selection-%03d", i)); err != nil {
			t.Fatal(err)
		}
		if err := handler.annotations.SetBookmark(eventID, ""); err != nil {
			t.Fatal(err)
		}
	}
	large, err := handler.annotations.CreateSelection("large")
	if err != nil {
		t.Fatal(err)
	}
	for i := range selected {
		if err := handler.annotations.AddToSelection(large, fmt.Sprintf("%016x", i+1)); err != nil {
			t.Fatal(err)
		}
	}

	for _, test := range []struct {
		tool  string
		args  map[string]any
		total int
	}{
		{"list_tags", map[string]any{}, listed},
		{"list_selections", map[string]any{}, listed + 1},
		{"list_bookmarks", map[string]any{}, listed},
		{"get_selection_events", map[string]any{"selection_id": large}, selected},
	} {
		t.Run(test.tool, func(t *testing.T) {
			call := func(args map[string]any) listPage {
				t.Helper()
				result := dispatchTool(t, handler, test.tool, args)
				if result.IsError || result.RPCError != "" {
					t.Fatalf("%s %v failed: %.300s%s", test.tool, args, result.Text, result.RPCError)
				}
				var page listPage
				if err := json.Unmarshal([]byte(result.Text), &page); err != nil {
					t.Fatalf("decode %s: %v", test.tool, err)
				}
				return page
			}
			first := call(test.args)
			if first.Count != DefaultLimit || len(first.entries()) != DefaultLimit || first.Total != test.total ||
				!first.HasMore || first.NextOffset == nil || *first.NextOffset != DefaultLimit {
				t.Fatalf("%s without paging = count %d, %d entries, total %d, has_more %t, next_offset %v; want the first %d of %d and more",
					test.tool, first.Count, len(first.entries()), first.Total, first.HasMore, first.NextOffset, DefaultLimit, test.total)
			}

			var all []string
			offset := 0
			for {
				args := map[string]any{"limit": MaxLimit, "offset": offset}
				for key, value := range test.args {
					args[key] = value
				}
				page := call(args)
				all = append(all, page.entries()...)
				if !page.HasMore {
					break
				}
				offset = *page.NextOffset
			}
			distinct := slices.Clone(all)
			slices.Sort(distinct)
			if len(all) != test.total || len(slices.Compact(distinct)) != test.total {
				t.Fatalf("%s pages = %d entries, %d distinct; want each of %d once", test.tool, len(all), len(distinct), test.total)
			}
			if !slices.Equal(first.entries(), all[:DefaultLimit]) {
				t.Fatalf("%s first page differs from the start of the paged list", test.tool)
			}
		})
	}
}

// An event ID that names no event used to answer an empty tag list, so a typo
// looked like an event without tags.
func TestEventTagsOfAnUnknownEventAreRefused(t *testing.T) {
	handler := newContractHandler(t)
	for _, eventID := range []string{"ffffffffffffffff", "not-an-event-id"} {
		result := dispatchTool(t, handler, "get_event_tags", map[string]any{"event_id": eventID})
		if !result.IsError || !strings.Contains(result.Text, eventID) {
			t.Errorf("get_event_tags of %q = %s, want a tool error that names it", eventID, result.Text)
		}
	}
	known := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)
	if result := dispatchTool(t, handler, "get_event_tags", map[string]any{"event_id": known}); result.IsError {
		t.Fatalf("get_event_tags of a case event = %s, want its tags", result.Text)
	}
}

// A from after its to used to read nothing, which looked like an empty range.
// Every tool that takes both refuses it, as the web API does.
func TestTimeRangesThatEndBeforeTheyStartAreRefused(t *testing.T) {
	handler := newContractHandler(t)
	reversed := map[string]any{"from": "2026-01-09T00:00:00Z", "to": "2026-01-08T00:00:00Z"}
	for _, tool := range []string{
		"search_events", "get_filtered_counts", "get_time_buckets", "get_buckets_by_type", "get_buckets_by_score",
		"summarize_time_range", "get_file_activity", "get_process_activity", "get_registry_activity",
	} {
		result := dispatchTool(t, handler, tool, reversed)
		if !result.IsError || !strings.Contains(result.Text, "from must be before or equal to to") {
			t.Errorf("%s with from after to = %.300s, want a tool error that says so", tool, result.Text)
		}
	}
	equal := map[string]any{"from": "2026-01-08T14:05:07Z", "to": "2026-01-08T14:05:07Z"}
	if result := dispatchTool(t, handler, "get_filtered_counts", equal); result.IsError {
		t.Fatalf("get_filtered_counts with from equal to to = %s, want counts", result.Text)
	}
}
