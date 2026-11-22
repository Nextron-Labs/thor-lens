package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// processTreeAudit is a scan in which explorer.exe started cmd.exe, which
// started test.exe; a parent of other.exe is named but not logged.
const processTreeAudit = `{"id":"p-explorer","object":{"type":"process","pid":10,"name":"explorer.exe","command":"C:\\Windows\\explorer.exe","owner":"HOST\\user","image":{"type":"file","path":"C:\\Windows\\explorer.exe"},"parent_info":{"pid":0,"exe":"","command":""},"tree":["C:\\Windows\\explorer.exe"],"created":"2026-08-03T18:00:00Z"},"timestamps":{"CREATED":"2026-08-03T18:00:00Z","IMAGE_MODIFIED":"2024-04-01T07:00:00Z"},"reasons":null,"references":null}
{"id":"p-cmd","object":{"type":"process","pid":30,"name":"cmd.exe","command":"cmd.exe /s /c \"test.exe\"","owner":"HOST\\user","image":{"type":"file","path":"C:\\Windows\\System32\\cmd.exe"},"parent_info":{"pid":10,"exe":"C:\\Windows\\explorer.exe","command":""},"tree":["C:\\Windows\\explorer.exe","C:\\Windows\\System32\\cmd.exe"],"created":"2026-08-03T18:03:00Z"},"timestamps":{"CREATED":"2026-08-03T18:03:00Z"},"reasons":null,"references":null}
{"id":"p-test","object":{"type":"process","pid":40,"name":"test.exe","command":"test.exe","owner":"HOST\\user","image":{"type":"file","path":"C:\\xampp\\htdocs\\test.exe"},"parent_info":{"pid":30,"exe":"C:\\Windows\\System32\\cmd.exe","command":""},"tree":["C:\\Windows\\explorer.exe","C:\\Windows\\System32\\cmd.exe","C:\\xampp\\htdocs\\test.exe"],"created":"2026-08-03T18:04:00Z"},"timestamps":{"CREATED":"2026-08-03T18:04:00Z"},"reasons":null,"references":null}
{"id":"p-other","object":{"type":"process","pid":50,"name":"other.exe","command":"other.exe","owner":"HOST\\user","image":{"type":"file","path":"C:\\Tools\\other.exe"},"parent_info":{"pid":4,"exe":"","command":""},"tree":["(PID 4)","C:\\Tools\\other.exe"],"created":"2026-08-03T17:00:00Z"},"timestamps":{"CREATED":"2026-08-03T17:00:00Z"},"reasons":null,"references":null}
{"id":"a-file","object":{"type":"file","path":"C:\\case\\file.exe"},"timestamps":{"CREATED":"2026-08-03T18:00:00Z"},"reasons":null,"references":null}
`

func processTreeEventID(t *testing.T, handler *APIHandler, objectID string) string {
	t.Helper()
	result, err := handler.query.GetEvents(storage.EventsFilter{IncludeUntimed: true, Limit: 100})
	if err != nil {
		t.Fatalf("get fixture events: %v", err)
	}
	for _, event := range result.Events {
		if event.ObjectID == objectID && (event.TimeKind == "CREATED") {
			return event.EventID
		}
	}
	t.Fatalf("fixture event %q not found", objectID)
	return ""
}

func requestProcessTree(handler *APIHandler, eventID string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/event/{id}/process-tree", handler.HandleProcessTree)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/event/"+eventID+"/process-tree", nil))
	return response
}

func TestHandleProcessTreeReturnsTheScanInTreeOrder(t *testing.T) {
	handler := newReferenceTargetTestHandler(t, processTreeAudit)
	pivotID := processTreeEventID(t, handler, "p-cmd")

	response := requestProcessTree(handler, pivotID)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	var tree processTreeResponse
	if err := json.Unmarshal(response.Body.Bytes(), &tree); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if tree.EventID != pivotID || tree.ProcessCount != 4 || tree.Truncated {
		t.Fatalf("tree = event %q, %d processes, truncated %t", tree.EventID, tree.ProcessCount, tree.Truncated)
	}

	type row struct {
		depth            int
		name             string
		relation, source string
		hasEvent         bool
	}
	want := []row{
		// The unlogged PID 4 has no start time and comes first.
		{0, "", storage.ProcessRelationOther, storage.ProcessSourceParentInfo, false},
		{1, "other.exe", storage.ProcessRelationOther, storage.ProcessSourceObject, true},
		{0, "explorer.exe", storage.ProcessRelationAncestor, storage.ProcessSourceObject, true},
		{1, "cmd.exe", storage.ProcessRelationPivot, storage.ProcessSourceObject, true},
		{2, "test.exe", storage.ProcessRelationChild, storage.ProcessSourceObject, true},
	}
	if len(tree.Nodes) != len(want) {
		t.Fatalf("nodes = %d, want %d: %s", len(tree.Nodes), len(want), response.Body.String())
	}
	for index, node := range tree.Nodes {
		got := row{node.Depth, node.Name, node.Relation, node.Source, node.EventID != ""}
		if got != want[index] || node.ID != index+1 {
			t.Fatalf("node %d = %+v (id %d), want %+v", index, got, node.ID, want[index])
		}
	}
	pivot := tree.Nodes[tree.PivotNodeID-1]
	if pivot.EventID != pivotID || pivot.ParentID != tree.Nodes[2].ID || pivot.ChildCount != 1 {
		t.Fatalf("pivot = %+v", pivot)
	}
	// A root has no parent_id, and a process without a score still has one.
	if body := response.Body.String(); !strings.Contains(body, `"score":0`) || strings.Contains(body, `"parent_id":0`) {
		t.Fatalf("encoding: %s", body)
	}
}

func TestHandleProcessTreeRefusesAnEventThatIsNoProcess(t *testing.T) {
	handler := newReferenceTargetTestHandler(t, processTreeAudit)

	response := requestProcessTree(handler, processTreeEventID(t, handler, "a-file"))
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "not a process") {
		t.Fatalf("file event: status = %d body=%s", response.Code, response.Body.String())
	}
	response = requestProcessTree(handler, "0000000000000000")
	if response.Code != http.StatusNotFound {
		t.Fatalf("unknown event: status = %d body=%s", response.Code, response.Body.String())
	}
}

// processDetailAudit is a scan with a web server that listens and serves one
// client, the file of its image, and a file elsewhere.
const processDetailAudit = `{"id":"p-httpd","object":{"type":"process","pid":5008,"name":"httpd.exe","command":"httpd.exe","owner":"HOST\\user","session":"Console","image":{"type":"file","path":"C:\\xampp\\apache\\bin\\httpd.exe","pe_info":{"signed":false,"signatures":null}},"parent_info":{"pid":0,"exe":"","command":""},"tree":["C:\\xampp\\apache\\bin\\httpd.exe"],"created":"2026-08-03T18:00:00Z","listen_ports":[80],"connections":[{"status":"LISTEN","ip":"0.0.0.0","port":80,"protocol":"TCP"},{"status":"ESTABLISHED","ip":"10.0.0.5","port":80,"remote_ip":"203.0.113.7","remote_port":51000,"protocol":"TCP"}],"handles":[{"name":"\\BaseNamedObjects\\ap_mutex","handle":412,"handle_type":"Mutant"}],"threads":[]},"timestamps":{"CREATED":"2026-08-03T18:00:00Z"},"reasons":null,"references":null}
{"id":"f-httpd","object":{"type":"file","path":"C:\\xampp\\apache\\bin\\httpd.exe"},"timestamps":{"CREATED":"2026-08-01T18:00:00Z","MODIFIED":"2026-08-02T18:00:00Z"},"reasons":null,"references":null}
{"id":"a-file","object":{"type":"file","path":"C:\\case\\file.exe"},"timestamps":{"CREATED":"2026-08-03T18:00:00Z"},"reasons":null,"references":null}
`

func requestProcessAPI(handler *APIHandler, path string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/event/{id}/process", handler.HandleProcessDetail)
	mux.HandleFunc("GET /api/event/{id}/system-location", handler.HandleSystemLocation)
	mux.HandleFunc("GET /api/systems", handler.HandleSystems)
	mux.HandleFunc("GET /api/system-tree", handler.HandleSystemTree)
	mux.HandleFunc("GET /api/system-sections", handler.HandleSystemSections)
	mux.HandleFunc("GET /api/system-list", handler.HandleSystemList)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	return response
}

func TestHandleSystemsNamesAProcessEventOfEachScan(t *testing.T) {
	handler := newReferenceTargetTestHandler(t, processDetailAudit)

	response := requestProcessAPI(handler, "/api/systems")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	var listed systemsResponse
	if err := json.Unmarshal(response.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(listed.Systems) != 1 || listed.Truncated {
		t.Fatalf("systems = %+v", listed)
	}
	system := listed.Systems[0]
	if system.ProcessCount != 1 || system.Key == "" || system.Rows != 4 || system.ProcessEventID != processTreeEventID(t, handler, "p-httpd") {
		t.Fatalf("system = %+v", system)
	}
	// The event opens the scan's tree, which names the scan by its key.
	response = requestProcessTree(handler, system.ProcessEventID)
	var tree processTreeResponse
	if err := json.Unmarshal(response.Body.Bytes(), &tree); err != nil || response.Code != http.StatusOK {
		t.Fatalf("tree of the scan: status = %d body=%s", response.Code, response.Body.String())
	}
	if tree.ScanKey != system.Key {
		t.Fatalf("tree scan key = %q, want %q", tree.ScanKey, system.Key)
	}
}

func TestHandleSystemTreeReturnsALevelAndASearch(t *testing.T) {
	handler := newReferenceTargetTestHandler(t, processDetailAudit)
	var listed systemsResponse
	if err := json.Unmarshal(requestProcessAPI(handler, "/api/systems").Body.Bytes(), &listed); err != nil || len(listed.Systems) != 1 {
		t.Fatalf("systems: %v %+v", err, listed)
	}
	system := url.QueryEscape(listed.Systems[0].Key)

	level := func(query string) systemTreeResponse {
		t.Helper()
		response := requestProcessAPI(handler, "/api/system-tree?system="+system+"&"+query)
		if response.Code != http.StatusOK {
			t.Fatalf("%s: status = %d body=%s", query, response.Code, response.Body.String())
		}
		var tree systemTreeResponse
		if err := json.Unmarshal(response.Body.Bytes(), &tree); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		return tree
	}
	names := func(tree systemTreeResponse) []string {
		listed := make([]string, 0, len(tree.Nodes))
		for _, node := range tree.Nodes {
			listed = append(listed, node.Name)
		}
		return listed
	}

	if roots := level("kind=files"); len(roots.Nodes) != 1 || roots.Nodes[0].Name != "C:" || roots.Nodes[0].Path != "c:" || roots.Truncated {
		t.Fatalf("roots = %+v", roots)
	}
	apache := level("kind=files&path=" + url.QueryEscape("c:/xampp/apache/bin"))
	if got := names(apache); len(got) != 1 || got[0] != "httpd.exe" || apache.Nodes[0].Objects != 2 || apache.Nodes[0].EventID == "" || apache.Path != "c:/xampp/apache/bin" {
		t.Fatalf("level = %+v", apache)
	}
	// A minimum score keeps the entries that reach it; no file of this log
	// has a score.
	if scored := level("kind=files&min_score=1"); len(scored.Nodes) != 0 {
		t.Fatalf("level with a minimum score = %+v", scored)
	}
	if all := level("kind=files&min_score=0"); len(all.Nodes) != 1 {
		t.Fatalf("level with the minimum score 0 = %+v", all)
	}
	found := level("kind=files&q=FILE.EXE")
	if got := names(found); len(got) != 1 || got[0] != `C:\case\file.exe` || found.Search != "FILE.EXE" || found.Path != "" || found.Total != 1 {
		t.Fatalf("search = %+v", found)
	}
	// The process's image is a path of the tree too. No path of this log is
	// referenced only: each has its file.
	if got := apache.Nodes[0].Types; len(got) != 2 || got[0] != "file" || got[1] != "process" || apache.Nodes[0].Referenced {
		t.Fatalf("httpd.exe = %+v", apache.Nodes[0])
	}
	if referenced := level("kind=files&referenced=1"); len(referenced.Nodes) != 0 {
		t.Fatalf("referenced only = %+v", referenced)
	}
	// A case without registry objects has an empty tree, as an empty list.
	response := requestProcessAPI(handler, "/api/system-tree?kind=registry&system="+system)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"nodes":[]`) {
		t.Fatalf("registry: status = %d body=%s", response.Code, response.Body.String())
	}

	for query, want := range map[string]string{
		"kind=mutexes&system=" + system: "kind must be files or registry",
		"kind=files":                    "system is required",
	} {
		response := requestProcessAPI(handler, "/api/system-tree?"+query)
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), want) {
			t.Errorf("%s: status = %d body=%s", query, response.Code, response.Body.String())
		}
	}
}

func TestHandleSystemLocationPlacesAnEventInItsTree(t *testing.T) {
	handler := newReferenceTargetTestHandler(t, processDetailAudit)

	location := func(objectID string) storage.SystemLocation {
		t.Helper()
		response := requestProcessAPI(handler, "/api/event/"+processTreeEventID(t, handler, objectID)+"/system-location")
		if response.Code != http.StatusOK {
			t.Fatalf("%s: status = %d body=%s", objectID, response.Code, response.Body.String())
		}
		var placed storage.SystemLocation
		if err := json.Unmarshal(response.Body.Bytes(), &placed); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		return placed
	}
	if file := location("f-httpd"); file.Kind != storage.SystemTreeFiles || file.Path != "c:/xampp/apache/bin/httpd.exe" || file.ScanKey == "" {
		t.Fatalf("file = %+v", file)
	}
	if process := location("p-httpd"); process.Kind != storage.SystemTreeProcesses || process.Path != "" {
		t.Fatalf("process = %+v", process)
	}
	// On request a process is placed by its image in the file tree.
	response := requestProcessAPI(handler, "/api/event/"+processTreeEventID(t, handler, "p-httpd")+"/system-location?tree=files")
	var image storage.SystemLocation
	if err := json.Unmarshal(response.Body.Bytes(), &image); err != nil || image.Kind != storage.SystemTreeFiles || image.Path != "c:/xampp/apache/bin/httpd.exe" {
		t.Fatalf("image of the process = %+v, error %v, body=%s", image, err, response.Body.String())
	}
	if response := requestProcessAPI(handler, "/api/event/0000000000000000/system-location"); response.Code != http.StatusNotFound {
		t.Fatalf("unknown event: status = %d body=%s", response.Code, response.Body.String())
	}
}

func TestHandleProcessDetailReturnsConnectionsHandlesAndRelatedObjects(t *testing.T) {
	handler := newReferenceTargetTestHandler(t, processDetailAudit)
	eventID := processTreeEventID(t, handler, "p-httpd")

	response := requestProcessAPI(handler, "/api/event/"+eventID+"/process")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	var detail storage.ProcessDetail
	if err := json.Unmarshal(response.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if detail.EventID != eventID || detail.PID == nil || *detail.PID != 5008 || detail.Session != "Console" {
		t.Fatalf("detail = %+v", detail)
	}
	if detail.Signed == nil || *detail.Signed {
		t.Fatalf("signed = %v, want false", detail.Signed)
	}
	if detail.ConnectionCount != 2 || detail.Connections[0].Status != "LISTEN" || detail.Connections[1].RemoteIP != "203.0.113.7" {
		t.Fatalf("connections = %+v", detail.Connections)
	}
	if detail.HandleCount != 1 || detail.Handles[0].Type != "Mutant" || detail.MemoryScanned {
		t.Fatalf("handles = %+v, memory scanned %t", detail.Handles, detail.MemoryScanned)
	}
	// The image's file, one object with a row per timestamp.
	if len(detail.Related) != 1 || detail.Related[0].ObjectType != "file" || detail.Related[0].Objects != 1 || detail.Related[0].Rows != 2 {
		t.Fatalf("related = %+v", detail.Related)
	}

	response = requestProcessAPI(handler, "/api/event/"+processTreeEventID(t, handler, "a-file")+"/process")
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "not a process") {
		t.Fatalf("file event: status = %d body=%s", response.Code, response.Body.String())
	}
	if response = requestProcessAPI(handler, "/api/event/0000000000000000/process"); response.Code != http.StatusNotFound {
		t.Fatalf("unknown event: status = %d body=%s", response.Code, response.Body.String())
	}
}

func TestHandleSystemSectionsAndListReturnTheListsOfAScan(t *testing.T) {
	handler := newReferenceTargetTestHandler(t, processDetailAudit)
	var listed systemsResponse
	if err := json.Unmarshal(requestProcessAPI(handler, "/api/systems").Body.Bytes(), &listed); err != nil || len(listed.Systems) != 1 {
		t.Fatalf("systems: %v %+v", err, listed)
	}
	system := url.QueryEscape(listed.Systems[0].Key)

	response := requestProcessAPI(handler, "/api/system-sections?system="+system)
	var sections systemSectionsResponse
	if err := json.Unmarshal(response.Body.Bytes(), &sections); err != nil || response.Code != http.StatusOK {
		t.Fatalf("sections: status = %d body=%s", response.Code, response.Body.String())
	}
	// The process has sockets; the audit trail has nothing for another list.
	if len(sections.Sections) != 1 || sections.Sections[0].ID != "connections" || sections.Sections[0].Count != nil || sections.Sections[0].Group != "Network" {
		t.Fatalf("sections = %+v", sections.Sections)
	}

	response = requestProcessAPI(handler, "/api/system-list?list=connections&system="+system)
	var list systemListResponse
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil || response.Code != http.StatusOK {
		t.Fatalf("list: status = %d body=%s", response.Code, response.Body.String())
	}
	if list.Label != "Network connections" || list.Total != 2 || list.Truncated || len(list.Rows) != 2 || list.Columns[0].ID != "process" {
		t.Fatalf("list = %+v", list)
	}
	first := list.Rows[0]
	if first.EventID != processTreeEventID(t, handler, "p-httpd") || *first.Cells[0] != "httpd.exe" || *first.Cells[2] != "ESTABLISHED" || *first.Cells[4] != "203.0.113.7:51000" {
		t.Fatalf("first row = %+v", first)
	}
	// The second row alone, as a later page; the total is that of the list.
	response = requestProcessAPI(handler, "/api/system-list?list=connections&offset=1&system="+system)
	var page systemListResponse
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil || len(page.Rows) != 1 || page.Offset != 1 || page.Total != 2 || page.Truncated || *page.Rows[0].Cells[2] != "LISTEN" {
		t.Fatalf("page = %+v, error %v, body=%s", page, err, response.Body.String())
	}
	response = requestProcessAPI(handler, "/api/system-list?list=connections&system="+system)
	// A value the object does not have is null, and a list without rows an
	// empty array.
	if body := response.Body.String(); !strings.Contains(body, `"LISTEN","0.0.0.0:80",null`) {
		t.Fatalf("encoding: %s", body)
	}
	if response = requestProcessAPI(handler, "/api/system-list?list=users&system="+system); !strings.Contains(response.Body.String(), `"rows":[]`) {
		t.Fatalf("empty list: %s", response.Body.String())
	}

	for path, want := range map[string]string{
		"/api/system-list?list=handles&system=" + system:              "list must be an id",
		"/api/system-list?list=users":                                 "system is required",
		"/api/system-list?list=users&offset=-1&system=" + system:      "offset must be an integer",
		"/api/system-tree?kind=files&offset=x&system=" + system:       "offset must be an integer",
		"/api/system-tree?kind=files&min_score=101&system=" + system:  "min_score must be an integer between 0 and 100",
		"/api/system-tree?kind=files&min_score=high&system=" + system: "min_score must be an integer between 0 and 100",
		"/api/system-sections":                                        "system is required",
	} {
		response := requestProcessAPI(handler, path)
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), want) {
			t.Errorf("%s: status = %d body=%s", path, response.Code, response.Body.String())
		}
	}
}
