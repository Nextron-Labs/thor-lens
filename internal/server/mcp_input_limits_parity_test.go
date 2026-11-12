package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// inputLimitCase is one text value and what the web API does with it.
type inputLimitCase struct {
	name     string
	input    string
	accepted bool   // the web API stores the value
	stored   string // what it stores when it accepts the value
}

// inputLimitWriter stores a value through one route or tool. write reports
// whether the call succeeded; read returns the values that the writer's
// target holds, so what read adds across a call is what the call stored.
type inputLimitWriter struct {
	name  string
	write func(t *testing.T, input string) bool
	read  func(t *testing.T) []string
}

// The web UI and the MCP write tools store the same kinds of text. Every value
// goes through the web API on one copy of the case and through each MCP tool
// that writes that kind of text on a second copy. Both must accept or refuse
// it, and both must store the same value: an agent must not save a tag,
// comment, bookmark label, selection name or exclusion pattern that the
// analyst's UI would refuse, or keep the blanks that the web API trims. The
// limits count bytes, as the web API always has.
func TestMCPTagLimitsMatchHTTPAPI(t *testing.T) {
	webService, _ := newExclusionParityService(t)
	agentService, agent := newExclusionParityService(t)
	webEvent := visibleEventIDs(t, webService)[0]
	agentEvents := visibleEventIDs(t, agentService)
	// add_tag, add_comment and set_bookmark write the first event; the
	// annotation bundle writes the second, a child of the first.
	direct, child := agentEvents[0], agentEvents[1]
	// bulk_add_tag stores agent tags as add_tag does, so it writes a third
	// copy of the case.
	bulkService, bulkAgent := newExclusionParityService(t)
	bulkEvent := visibleEventIDs(t, bulkService)[0]

	web := func(method, path, argument, refusal string, read func(*testing.T) []string) inputLimitWriter {
		return inputLimitWriter{method + " " + path, func(t *testing.T, input string) bool {
			response := webRequest(t, webService.Config.Handler, method, path, map[string]string{argument: input})
			if response.Code == http.StatusOK {
				return true
			}
			var body struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(response.Body.Bytes(), &body)
			if response.Code != http.StatusBadRequest || body.Error != refusal {
				t.Errorf("%s %s: status %d, error %q; want 400, %q", method, path, response.Code, body.Error, refusal)
			}
			return false
		}, read}
	}
	tool := func(name, tool string, arguments func(input string) map[string]any, read func(*testing.T) []string) inputLimitWriter {
		return inputLimitWriter{name, func(t *testing.T, input string) bool {
			return mcpToolSucceeds(t, agent, tool, arguments(input))
		}, read}
	}
	// A run comments on an event once, so every bundle is its own run.
	bundleRuns := 0
	bundle := func(arguments map[string]any) map[string]any {
		bundleRuns++
		values := map[string]any{
			"event_id": child, "tags": []any{"input-limits"}, "comment": fmt.Sprintf("bundle %d", bundleRuns),
			"run_id": fmt.Sprintf("input-limits-%d", bundleRuns), "scenario_id": "input-limits",
			"seed_event_id": direct, "parent_event_id": direct, "evidence_event_ids": []any{child, direct},
			"relationship": "same source log", "relation_type": "same_source_log", "candidate_family": "input-limits",
			"severity": "medium", "disposition": "suspicious", "gate_version": "score-shadow-v1", "reason": "input limits",
		}
		for name, value := range arguments {
			values[name] = value
		}
		return values
	}
	tags := func(service *httptest.Server, eventID, category string) func(*testing.T) []string {
		return func(t *testing.T) []string { return eventTags(t, service, eventID, category) }
	}
	comments := func(service *httptest.Server, eventID string) func(*testing.T) []string {
		return func(t *testing.T) []string { return eventComments(t, service, eventID) }
	}
	labels := func(service *httptest.Server, eventID, category string) func(*testing.T) []string {
		return func(t *testing.T) []string { return eventBookmarkLabels(t, service, eventID, category) }
	}

	fields := []struct {
		name    string
		cases   []inputLimitCase
		writers []inputLimitWriter // the web API first
	}{
		{"tag", []inputLimitCase{
			{"surrounding blanks", "  padded-tag \t", true, "padded-tag"},
			{"64 bytes", strings.Repeat("t", 64), true, strings.Repeat("t", 64)},
			{"64 bytes and blanks", " " + strings.Repeat("u", 64) + " ", true, strings.Repeat("u", 64)},
			{"65 bytes", strings.Repeat("v", 65), false, ""},
			{"100 characters and blanks", " " + strings.Repeat("w", 100) + " ", false, ""},
			{"32 two-byte characters", strings.Repeat("é", 32), true, strings.Repeat("é", 32)},
			{"33 two-byte characters", strings.Repeat("ü", 33), false, ""},
			{"blank", "   ", false, ""},
		}, []inputLimitWriter{
			web(http.MethodPost, "/api/event/"+webEvent+"/tags", "tag", "Tag must be between 1 and 64 characters", tags(webService, webEvent, "human")),
			tool("add_tag", "add_tag", func(input string) map[string]any {
				return map[string]any{"event_id": direct, "tag": input}
			}, tags(agentService, direct, "agent")),
			{"bulk_add_tag", func(t *testing.T, input string) bool {
				return mcpToolSucceeds(t, bulkAgent, "bulk_add_tag", map[string]any{"event_ids": []any{bulkEvent}, "tag": input})
			}, tags(bulkService, bulkEvent, "agent")},
			tool("apply_agent_annotation_bundle tags", "apply_agent_annotation_bundle", func(input string) map[string]any {
				return bundle(map[string]any{"tags": []any{input}})
			}, tags(agentService, child, "agent")),
		}},
		{"comment", []inputLimitCase{
			{"surrounding blanks", "\n  padded comment \t", true, "padded comment"},
			{"10,000 bytes", strings.Repeat("c", 10_000), true, strings.Repeat("c", 10_000)},
			{"10,001 bytes", strings.Repeat("d", 10_001), false, ""},
			{"blank", " \n ", false, ""},
		}, []inputLimitWriter{
			web(http.MethodPost, "/api/event/"+webEvent+"/comments", "comment", "Comment must be between 1 and 10000 characters", comments(webService, webEvent)),
			tool("add_comment", "add_comment", func(input string) map[string]any {
				return map[string]any{"event_id": direct, "comment": input}
			}, comments(agentService, direct)),
			tool("apply_agent_annotation_bundle comment", "apply_agent_annotation_bundle", func(input string) map[string]any {
				return bundle(map[string]any{"comment": input})
			}, comments(agentService, child)),
		}},
		{"bookmark label", []inputLimitCase{
			// The first case bookmarks the event; the others relabel it.
			{"blank", "   ", true, ""},
			{"surrounding blanks", "  padded label  ", true, "padded label"},
			{"256 bytes", strings.Repeat("l", 256), true, strings.Repeat("l", 256)},
			{"257 bytes", strings.Repeat("m", 257), false, ""},
			{"300 characters", strings.Repeat("n", 300), false, ""},
		}, []inputLimitWriter{
			web(http.MethodPut, "/api/event/"+webEvent+"/bookmark", "label", "Bookmark label must not exceed 256 characters", labels(webService, webEvent, "human")),
			tool("set_bookmark", "set_bookmark", func(input string) map[string]any {
				return map[string]any{"event_id": direct, "label": input}
			}, labels(agentService, direct, "agent")),
			tool("apply_agent_annotation_bundle bookmark_label", "apply_agent_annotation_bundle", func(input string) map[string]any {
				return bundle(map[string]any{"bookmark": true, "bookmark_label": input})
			}, labels(agentService, child, "agent")),
		}},
		{"selection name", []inputLimitCase{
			{"surrounding blanks", "  padded selection  ", true, "padded selection"},
			{"128 bytes", strings.Repeat("s", 128), true, strings.Repeat("s", 128)},
			{"129 bytes", strings.Repeat("x", 129), false, ""},
			{"200 characters", strings.Repeat("y", 200), false, ""},
			{"blank", "   ", false, ""},
		}, []inputLimitWriter{
			web(http.MethodPost, "/api/selections", "name", "Selection name must be between 1 and 128 characters",
				func(t *testing.T) []string { return selectionNames(t, webService) }),
			tool("create_selection", "create_selection", func(input string) map[string]any {
				return map[string]any{"name": input}
			}, func(t *testing.T) []string { return selectionNames(t, agentService) }),
		}},
		{"exclusion pattern", []inputLimitCase{
			{"surrounding blanks", "  padded pattern  ", true, "padded pattern"},
			{"1,000 bytes", strings.Repeat("p", 1000), true, strings.Repeat("p", 1000)},
			{"1,001 bytes", strings.Repeat("q", 1001), false, ""},
			{"blank", "   ", false, ""},
		}, []inputLimitWriter{
			// The web API words a pattern that is too long like a missing one.
			web(http.MethodPost, "/api/exclusion-filters", "pattern", "Pattern is required",
				func(t *testing.T) []string { return exclusionPatterns(t, webService) }),
			tool("add_exclusion_filter", "add_exclusion_filter", func(input string) map[string]any {
				return map[string]any{"pattern": input}
			}, func(t *testing.T) []string { return exclusionPatterns(t, agentService) }),
		}},
	}

	for _, field := range fields {
		t.Run(field.name, func(t *testing.T) {
			for _, test := range field.cases {
				want := []string{}
				if test.accepted {
					want = []string{test.stored}
				}
				for _, writer := range field.writers {
					before := writer.read(t)
					accepted := writer.write(t, test.input)
					stored := addedValues(before, writer.read(t))
					if accepted != test.accepted || !reflect.DeepEqual(stored, want) {
						t.Errorf("%s, %s (%d bytes): accepted = %v, stored %s; want accepted = %v, stored %s",
							writer.name, test.name, len(test.input), accepted, describeValues(stored), test.accepted, describeValues(want))
					}
				}
			}
		})
	}
}

// webRequest sends body as JSON through routes.
func webRequest(t *testing.T, routes http.Handler, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return routeResponse(t, routes, method, target, string(encoded))
}

// mcpToolSucceeds calls tool and reports whether it succeeded. A failure that
// is not a tool error, such as a transport failure, stops the test.
func mcpToolSucceeds(t *testing.T, client *mcpclient.Client, tool string, arguments map[string]any) bool {
	t.Helper()
	_, err := client.CallTool(t.Context(), tool, arguments)
	if err != nil && !strings.HasPrefix(err.Error(), "tool error") {
		t.Fatalf("%s: %v", tool, err)
	}
	return err == nil
}

func visibleEventIDs(t *testing.T, service *httptest.Server) []string {
	t.Helper()
	var page eventPageIDs
	getWebJSON(t, service, "/api/events?limit=100", &page)
	if len(page.ids()) < 2 {
		t.Fatalf("visible events = %v, want at least two", page.ids())
	}
	return page.ids()
}

// eventAnnotationValues is the annotation part of GET /api/event/{id}.
type eventAnnotationValues struct {
	TagDetails []struct {
		Name     string `json:"name"`
		Category string `json:"category"`
	} `json:"tag_details"`
	Comments []struct {
		Comment string `json:"comment"`
	} `json:"comments"`
	Bookmarks []struct {
		Label    string `json:"label"`
		Category string `json:"category"`
	} `json:"bookmarks"`
}

func eventAnnotations(t *testing.T, service *httptest.Server, eventID string) eventAnnotationValues {
	t.Helper()
	var detail eventAnnotationValues
	getWebJSON(t, service, "/api/event/"+eventID, &detail)
	return detail
}

func eventTags(t *testing.T, service *httptest.Server, eventID, category string) []string {
	values := []string{}
	for _, tag := range eventAnnotations(t, service, eventID).TagDetails {
		if tag.Category == category {
			values = append(values, tag.Name)
		}
	}
	return values
}

func eventComments(t *testing.T, service *httptest.Server, eventID string) []string {
	values := []string{}
	for _, comment := range eventAnnotations(t, service, eventID).Comments {
		values = append(values, comment.Comment)
	}
	return values
}

func eventBookmarkLabels(t *testing.T, service *httptest.Server, eventID, category string) []string {
	values := []string{}
	for _, bookmark := range eventAnnotations(t, service, eventID).Bookmarks {
		if bookmark.Category == category {
			values = append(values, bookmark.Label)
		}
	}
	return values
}

func selectionNames(t *testing.T, service *httptest.Server) []string {
	var selections []struct {
		Name string `json:"name"`
	}
	getWebJSON(t, service, "/api/selections", &selections)
	values := []string{}
	for _, selection := range selections {
		values = append(values, selection.Name)
	}
	return values
}

func exclusionPatterns(t *testing.T, service *httptest.Server) []string {
	var filters []struct {
		Pattern string `json:"pattern"`
	}
	getWebJSON(t, service, "/api/exclusion-filters", &filters)
	values := []string{}
	for _, filter := range filters {
		values = append(values, filter.Pattern)
	}
	return values
}

// addedValues returns the values of after that before does not hold, counting
// repeated values.
func addedValues(before, after []string) []string {
	remaining := map[string]int{}
	for _, value := range before {
		remaining[value]++
	}
	added := []string{}
	for _, value := range after {
		if remaining[value] > 0 {
			remaining[value]--
			continue
		}
		added = append(added, value)
	}
	return added
}

// describeValues shortens long values so that a failure stays readable.
func describeValues(values []string) string {
	described := make([]string, 0, len(values))
	for _, value := range values {
		if len(value) > 40 {
			value = fmt.Sprintf("%s…(%d bytes)", value[:20], len(value))
		}
		described = append(described, fmt.Sprintf("%q", value))
	}
	return "[" + strings.Join(described, " ") + "]"
}
