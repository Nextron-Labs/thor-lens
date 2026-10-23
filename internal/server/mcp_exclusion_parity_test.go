package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/importer"
)

// newExclusionParityService serves a case the way thorlens serve does, with
// the MCP endpoint on the web port. The case holds a score-80 file in
// C:\Temp, a score-90 and an unscored file under System32, and a score-60
// process an hour later. The analyst has hidden System32 through the web API.
func newExclusionParityService(t *testing.T) (*httptest.Server, *mcpclient.Client) {
	t.Helper()
	root := t.TempDir()
	casesDir := filepath.Join(root, "cases")
	caseDir := filepath.Join(casesDir, "parity")
	logPath := filepath.Join(root, "audit.jsonl")
	lines := []string{
		`{"id":"file:C:\\Temp\\evil.exe","object":{"type":"file","path":"C:\\Temp\\evil.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:05:07Z"},"reasons":[{"signature":{"score":80}}],"references":null}`,
		`{"id":"file:C:\\Windows\\System32\\backdoor.dll","object":{"type":"file","path":"C:\\Windows\\System32\\backdoor.dll"},"timestamps":{"MODIFIED":"2026-01-08T14:06:07Z"},"reasons":[{"signature":{"score":90}}],"references":null}`,
		`{"id":"file:C:\\Windows\\System32\\calc.exe","object":{"type":"file","path":"C:\\Windows\\System32\\calc.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:07:07Z"},"reasons":null,"references":null}`,
		`{"id":"process:evil","object":{"type":"process","name":"evil.exe","command_line":"evil.exe -run"},"timestamps":{"CREATED":"2026-01-08T15:10:00Z"},"reasons":[{"signature":{"score":60}}],"references":null}`,
	}
	if err := os.WriteFile(logPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Run(importer.Config{
		LogPaths: []string{logPath}, CaseName: "parity", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
	}); err != nil {
		t.Fatalf("import fixture: %v", err)
	}
	host, err := newCaseHost(Config{CasesDir: casesDir, Port: 8080, MCPPort: -1, ScenarioDir: filepath.Join(root, "scenarios")})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	t.Cleanup(host.Close)
	if err := host.activateCase(caseDir); err != nil {
		t.Fatalf("activateCase() error = %v", err)
	}
	mux := http.NewServeMux()
	host.registerRoutes(mux)
	service := httptest.NewServer(mux)
	t.Cleanup(service.Close)

	response, err := http.Post(service.URL+"/api/exclusion-filters", "application/json", strings.NewReader(`{"pattern":"System32"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/exclusion-filters = %d", response.StatusCode)
	}
	return service, mcpclient.NewClient(service.URL + "/mcp")
}

// getWebJSON decodes the JSON answer of a web API GET request.
func getWebJSON(t *testing.T, service *httptest.Server, path string, into any) {
	t.Helper()
	response, err := http.Get(service.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d", path, response.StatusCode)
	}
	if err := json.NewDecoder(response.Body).Decode(into); err != nil {
		t.Fatalf("decode GET %s: %v", path, err)
	}
}

// callMCPTool decodes the JSON result of an MCP tool call.
func callMCPTool(t *testing.T, client *mcpclient.Client, tool string, arguments map[string]any, into any) {
	t.Helper()
	result, err := client.CallTool(t.Context(), tool, arguments)
	if err != nil {
		t.Fatalf("%s %v: %v", tool, arguments, err)
	}
	if err := json.Unmarshal(result, into); err != nil {
		t.Fatalf("decode %s: %v: %s", tool, err, result)
	}
}

// eventPageIDs is the event IDs of an /api/events page or an MCP event list.
type eventPageIDs struct {
	Events []struct {
		EventID string `json:"event_id"`
	} `json:"events"`
}

func (page eventPageIDs) ids() []string {
	ids := make([]string, 0, len(page.Events))
	for _, event := range page.Events {
		ids = append(ids, event.EventID)
	}
	return ids
}

// The web UI applies the analyst's saved exclusion filters to its event list,
// facet counts and histograms. An agent reading the same case through MCP must
// get the same events and the same counts; otherwise it investigates evidence
// the analyst hid and reports numbers that disagree with the screen.
func TestMCPReadToolsAgreeWithTheWebUIUnderAnExclusionFilter(t *testing.T) {
	service, client := newExclusionParityService(t)

	t.Run("event list", func(t *testing.T) {
		var web, mcp eventPageIDs
		getWebJSON(t, service, "/api/events?limit=100", &web)
		callMCPTool(t, client, "search_events", map[string]any{"limit": 100}, &mcp)
		if len(web.ids()) != 2 || !reflect.DeepEqual(mcp.ids(), web.ids()) {
			t.Errorf("search_events = %v, web list = %v; want the same two visible events", mcp.ids(), web.ids())
		}
	})

	t.Run("high-score list", func(t *testing.T) {
		var web, search, mcp eventPageIDs
		getWebJSON(t, service, "/api/events?min_score=50&sort_by=score&sort_direction=desc&limit=100", &web)
		callMCPTool(t, client, "search_events", map[string]any{"min_score": 50, "sort_by": "score", "sort_descending": true}, &search)
		callMCPTool(t, client, "get_high_score_events", map[string]any{"min_score": 50}, &mcp)
		if len(web.ids()) != 2 || !reflect.DeepEqual(search.ids(), web.ids()) || !reflect.DeepEqual(mcp.ids(), web.ids()) {
			t.Errorf("get_high_score_events = %v, search_events = %v, web list = %v; want the same two visible events",
				mcp.ids(), search.ids(), web.ids())
		}
	})

	t.Run("facet counts", func(t *testing.T) {
		var web struct {
			ObjectTypes map[string]int64 `json:"object_types"`
			TimeKinds   map[string]int64 `json:"time_kinds"`
		}
		getWebJSON(t, service, "/api/filtered-counts", &web)
		want := map[string]int64{"file": 1, "process": 1}
		if !reflect.DeepEqual(web.ObjectTypes, want) {
			t.Fatalf("web facet counts = %v, want %v", web.ObjectTypes, want)
		}

		var filtered struct {
			ObjectTypes map[string]int64 `json:"object_types"`
			TimeKinds   map[string]int64 `json:"time_kinds"`
		}
		callMCPTool(t, client, "get_filtered_counts", map[string]any{}, &filtered)
		if !reflect.DeepEqual(filtered.ObjectTypes, web.ObjectTypes) || !reflect.DeepEqual(filtered.TimeKinds, web.TimeKinds) {
			t.Errorf("get_filtered_counts = %v %v, web = %v %v", filtered.ObjectTypes, filtered.TimeKinds, web.ObjectTypes, web.TimeKinds)
		}

		var typeCounts struct {
			Counts []struct {
				ObjectType string `json:"object_type"`
				Count      int64  `json:"count"`
			} `json:"counts"`
		}
		callMCPTool(t, client, "get_object_type_counts", map[string]any{}, &typeCounts)
		got := map[string]int64{}
		for _, count := range typeCounts.Counts {
			got[count.ObjectType] = count.Count
		}
		if !reflect.DeepEqual(got, web.ObjectTypes) {
			t.Errorf("get_object_type_counts = %v, web = %v", got, web.ObjectTypes)
		}
	})

	t.Run("histograms", func(t *testing.T) {
		for _, histogram := range []struct{ tool, path string }{
			{"get_time_buckets", "/api/buckets?bucket=hour"},
			{"get_buckets_by_type", "/api/buckets-by-type?bucket=hour"},
			{"get_buckets_by_score", "/api/buckets-by-score?bucket=hour"},
		} {
			var web []any
			getWebJSON(t, service, histogram.path, &web)
			var mcp struct {
				Buckets []any `json:"buckets"`
			}
			callMCPTool(t, client, histogram.tool, map[string]any{"bucket": "hour"}, &mcp)
			if len(web) != 2 || !reflect.DeepEqual(mcp.Buckets, web) {
				t.Errorf("%s = %v\nGET %s = %v\nwant the same two hourly buckets", histogram.tool, mcp.Buckets, histogram.path, web)
			}
		}
	})
}
