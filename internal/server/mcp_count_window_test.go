package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/importer"
)

// countWindowAuditLines are timed rows before, inside and after the analyst
// window of TestMCPCountsEqualTheWebAPIsForTheAnalystWindow, and untimed rows.
var countWindowAuditLines = []string{
	`{"id":"file:old","object":{"type":"file","path":"C:\\old.exe"},"timestamps":{"MODIFIED":"1985-03-01T08:00:00Z"},"reasons":null}`,
	`{"id":"file:early","object":{"type":"file","path":"C:\\early.exe"},"timestamps":{"MODIFIED":"2026-01-08T10:00:00Z"},"reasons":null}`,
	`{"id":"file:inside","object":{"type":"file","path":"C:\\inside.exe"},"timestamps":{"MODIFIED":"2026-01-09T12:00:00Z"},"reasons":[{"signature":{"score":70}}]}`,
	`{"id":"process:inside","object":{"type":"process","name":"inside.exe","command_line":"inside.exe"},"timestamps":{"CREATED":"2026-01-10T12:30:00Z"},"reasons":null}`,
	`{"id":"file:future","object":{"type":"file","path":"C:\\future.exe"},"timestamps":{"MODIFIED":"2106-02-07T06:28:15Z"},"reasons":null}`,
	`{"id":"file:untimed","object":{"type":"file","path":"C:\\untimed.exe"},"timestamps":{},"reasons":null}`,
}

// The web UI counts and draws its histogram in the analyst's Timeline window
// unless a filter drops it. An agent that asks the count and bucket tools for
// window "analyst" gets the same numbers as the web API for the window that
// get_case_info reports.
func TestMCPCountsEqualTheWebAPIsForTheAnalystWindow(t *testing.T) {
	root := t.TempDir()
	casesDir := filepath.Join(root, "cases")
	source := filepath.Join(root, "window.jsonl")
	if err := os.WriteFile(source, []byte(strings.Join(countWindowAuditLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	caseDir := filepath.Join(casesDir, "window-case")
	if _, err := importer.Run(importer.Config{
		LogPaths: []string{source}, CaseName: "window-case", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
	}); err != nil {
		t.Fatalf("import: %v", err)
	}
	if err := os.WriteFile(filepath.Join(caseDir, "ui_config.json"),
		[]byte(`{"timeline_min_date":"2026-01-09T00:00:00Z","timeline_future_days":7}`), 0o600); err != nil {
		t.Fatal(err)
	}
	host, err := newCaseHost(Config{CasesDir: casesDir, Port: 8080, MCPPort: -1, ScenarioDir: filepath.Join(root, "scenarios")})
	if err != nil {
		t.Fatalf("newCaseHost() error = %v", err)
	}
	t.Cleanup(host.Close)
	routes := serviceCaseRoutes(host)
	activateServiceCase(t, routes, "window-case")
	server := httptest.NewServer(routes)
	t.Cleanup(server.Close)
	client := mcpclient.NewClient(server.URL + "/mcp")

	callTool := func(name string, arguments map[string]any, into any) {
		t.Helper()
		reply, err := client.CallTool(t.Context(), name, arguments)
		if err != nil {
			t.Fatalf("MCP %s %v: %v", name, arguments, err)
		}
		if err := json.Unmarshal(reply, into); err != nil {
			t.Fatalf("decode MCP %s: %v", name, err)
		}
	}
	getWeb := func(path string, query url.Values, into any) {
		t.Helper()
		response, err := http.Get(server.URL + path + "?" + query.Encode())
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(into) != nil {
			t.Fatalf("GET %s?%s = %d, want counts", path, query.Encode(), response.StatusCode)
		}
	}

	var info struct {
		AnalystWindow struct {
			MinDate string `json:"min_date"`
			MaxDate string `json:"max_date"`
		} `json:"analyst_window"`
	}
	callTool("get_case_info", nil, &info)
	if info.AnalystWindow.MinDate != "2026-01-09T00:00:00Z" || info.AnalystWindow.MaxDate == "" {
		t.Fatalf("get_case_info analyst_window = %+v, want the window of ui_config.json", info.AnalystWindow)
	}
	// What the web UI sends for its default view.
	window := url.Values{"min_date": {info.AnalystWindow.MinDate}, "max_date": {info.AnalystWindow.MaxDate}}

	type facets struct {
		ObjectTypes map[string]int64 `json:"object_types"`
		TimeKinds   map[string]int64 `json:"time_kinds"`
		Hostnames   map[string]int64 `json:"hostnames"`
	}
	var web, agent facets
	counts := url.Values{"include_untimed": {"true"}}
	for key, values := range window {
		counts[key] = values
	}
	getWeb("/api/filtered-counts", counts, &web)
	callTool("get_filtered_counts", map[string]any{"window": "analyst"}, &agent)
	if !reflect.DeepEqual(web, agent) {
		t.Fatalf("get_filtered_counts window analyst = %+v, want the web API's %+v", agent, web)
	}
	if web.ObjectTypes["file"] != 2 || web.ObjectTypes["process"] != 1 {
		t.Fatalf("web counts %+v, want the untimed row and the two rows inside the window", web.ObjectTypes)
	}

	type bucket struct {
		Bucket     string           `json:"bucket"`
		Total      int64            `json:"total"`
		TypeCounts map[string]int64 `json:"type_counts"`
	}
	var webBuckets []bucket
	var agentBuckets struct {
		Buckets []bucket `json:"buckets"`
	}
	histogram := url.Values{"bucket": {"day"}}
	for key, values := range window {
		histogram[key] = values
	}
	getWeb("/api/buckets-by-type", histogram, &webBuckets)
	callTool("get_buckets_by_type", map[string]any{"bucket": "day", "window": "analyst"}, &agentBuckets)
	if len(webBuckets) != 2 || !reflect.DeepEqual(webBuckets, agentBuckets.Buckets) {
		t.Fatalf("get_buckets_by_type window analyst = %+v, want the web histogram's %+v", agentBuckets.Buckets, webBuckets)
	}

	// Without a min_date the web histogram still starts at 2000-01-01; the
	// bucket tools' default window holds the 1985 row too.
	var webYears []bucket
	var agentYears struct {
		Buckets []bucket `json:"buckets"`
	}
	getWeb("/api/buckets-by-type", url.Values{"bucket": {"year"}}, &webYears)
	callTool("get_buckets_by_type", map[string]any{"bucket": "year"}, &agentYears)
	if len(webYears) != 2 || webYears[0].Bucket != "2026-01-01T00:00:00Z" ||
		len(agentYears.Buckets) != 3 || agentYears.Buckets[0].Bucket != "1985-01-01T00:00:00Z" {
		t.Fatalf("year buckets: web %+v, MCP %+v; want the web's from 2026 and the MCP's from 1985", webYears, agentYears.Buckets)
	}
}
