package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// httpdObject is a web server as THOR 11 logs it: two listening sockets, one
// client, a handle, a PE-Sieve report and one memory range with a match.
const httpdObject = `{
	"type":"process","pid":5008,"name":"httpd.exe","command":"c:\\xampp\\apache\\bin\\httpd.exe",
	"image":{"type":"file","path":"C:\\xampp\\apache\\bin\\httpd.exe",
		"hashes":{"md5":"m","sha1":"s1","sha256":"s256"},
		"pe_info":{"company":" Apache Software Foundation ","description":"Apache HTTP Server","signed":true,
			"signatures":[{"certificate_name":"Apache"},{"certificate_name":"Apache"},{"certificate_name":"Timestamp CA"}]}},
	"session":"Console",
	"listen_ports":[443,80,8080],
	"connections":[
		{"status":"ESTABLISHED","ip":"10.0.0.5","port":80,"remote_ip":"203.0.113.7","remote_port":51000,"protocol":"tcp"},
		{"status":"LISTEN","ip":"0.0.0.0","port":80,"remote_ip":"0.0.0.0","protocol":"TCP"},
		{"status":"listen","ip":"::","port":443,"protocol":"TCP"}
	],
	"handles":[{"name":"\\BaseNamedObjects\\ap_mutex","handle":412,"handle_type":"Mutant"},{"name":"\\Device\\NamedPipe\\x"}],
	"threads":[{"id":1,"stack":[]},{"id":2,"stack":[]}],
	"pe_sieve":{"suspicious_sections":3,"replaced":0,"hdr_mod":0,"unreachable_file":0,"patched":1,"iat_hooked":0,"implanted":2,"other":0,"skipped":4,"errors":0},
	"sections":[
		{"name":"C:\\xampp\\apache\\bin\\httpd.exe","address":4214784,"size":4096,"sparse_data":{"length":4096},"permissions":{"readable":true,"writable":true,"executable":true}},
		{"name":"","address":8192,"size":16,"permissions":{"readable":true,"writable":false,"executable":false}}
	]
}`

func TestProcessDetailOfReadsConnectionsHandlesAndMemory(t *testing.T) {
	object, ok := parseProcessTreeObject(httpdObject)
	if !ok {
		t.Fatal("the fixture is no process object")
	}
	detail := processDetailOf(object)

	if detail.PID == nil || *detail.PID != 5008 || detail.Name != "httpd.exe" || detail.Session != "Console" {
		t.Fatalf("identity = %+v", detail)
	}
	if detail.Signed == nil || !*detail.Signed || !reflect.DeepEqual(detail.Signers, []string{"Apache", "Timestamp CA"}) {
		t.Fatalf("signature = %v %v", detail.Signed, detail.Signers)
	}
	if detail.Company != "Apache Software Foundation" || detail.SHA256 != "s256" || detail.MD5 != "m" || detail.SHA1 != "s1" {
		t.Fatalf("image = %+v", detail)
	}

	// Listening sockets first, a listen port without a socket of its own
	// after them, then the connection to a client. The wildcard a listening
	// socket carries as its remote address is no peer.
	wantConnections := []ProcessConnection{
		{Status: "LISTEN", IP: "0.0.0.0", Port: 80, Protocol: "TCP"},
		{Status: "LISTEN", IP: "::", Port: 443, Protocol: "TCP"},
		{Status: "LISTEN", Port: 8080},
		{Status: "ESTABLISHED", IP: "10.0.0.5", Port: 80, RemoteIP: "203.0.113.7", RemotePort: 51000, Protocol: "TCP"},
	}
	if !reflect.DeepEqual(detail.Connections, wantConnections) || detail.ConnectionCount != 4 {
		t.Fatalf("connections = %+v (count %d)", detail.Connections, detail.ConnectionCount)
	}
	wantHandles := []ProcessHandle{
		{Name: `\BaseNamedObjects\ap_mutex`, Type: "Mutant", Handle: "412"},
		{Name: `\Device\NamedPipe\x`},
	}
	if !reflect.DeepEqual(detail.Handles, wantHandles) || detail.HandleCount != 2 || detail.ThreadCount != 2 {
		t.Fatalf("handles = %+v (count %d), threads %d", detail.Handles, detail.HandleCount, detail.ThreadCount)
	}
	wantFindings := []ProcessMemoryFinding{{"implanted", 2}, {"patched", 1}, {"suspicious_sections", 3}, {"skipped", 4}}
	if !detail.MemoryScanned || !reflect.DeepEqual(detail.MemoryFindings, wantFindings) {
		t.Fatalf("memory findings = %+v (scanned %t)", detail.MemoryFindings, detail.MemoryScanned)
	}
	wantSections := []ProcessMemorySection{
		{Name: `C:\xampp\apache\bin\httpd.exe`, Address: 4214784, Size: 4096, Permissions: "rwx", HasData: true},
		{Address: 8192, Size: 16, Permissions: "r--"},
	}
	if !reflect.DeepEqual(detail.Sections, wantSections) || detail.SectionCount != 2 {
		t.Fatalf("sections = %+v", detail.Sections)
	}
}

func TestProcessDetailOfAnObjectWithoutTheLists(t *testing.T) {
	object, _ := parseProcessTreeObject(`{"type":"process","pid":"7","image":"C:\\a.exe","listen_ports":null,"connections":null,"handles":[],"pe_sieve":null}`)
	detail := processDetailOf(object)
	if detail.PID == nil || *detail.PID != 7 || detail.Name != "a.exe" || detail.Signed != nil || detail.MemoryScanned {
		t.Fatalf("detail = %+v", detail)
	}
	// The lists are empty arrays for the client, never null.
	encoded, err := json.Marshal(detail)
	if err != nil {
		t.Fatal(err)
	}
	var lists map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &lists); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"connections", "handles", "memory_findings", "sections", "related"} {
		if string(lists[name]) != "[]" {
			t.Errorf("%s = %s, want []", name, lists[name])
		}
	}
}

func TestBuildProcessTreeGivesANodeItsNetworkAndMemoryFacts(t *testing.T) {
	object, _ := parseProcessTreeObject(httpdObject)
	tree := buildProcessTree([]processTreeRecord{{object: object, eventID: "httpd", timeKind: "CREATED", isPivot: true}})
	if len(tree.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(tree.Nodes))
	}
	node := tree.Nodes[0]
	if !reflect.DeepEqual(node.ListenPorts, []int64{80, 443, 8080}) || node.RemoteConnections != 1 {
		t.Errorf("network = ports %v, remote %d", node.ListenPorts, node.RemoteConnections)
	}
	// Implanted and patched; the suspicious sections name the same ranges.
	if node.Session != "Console" || node.HandleCount != 2 || node.MemoryFindings != 3 {
		t.Errorf("node = session %q, handles %d, memory findings %d", node.Session, node.HandleCount, node.MemoryFindings)
	}
}

func TestSystemsAndRelatedObjectsStayInOneScan(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	start := time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC)
	write := func(eventID, objectID, hostname, scanID, sourceFile, objectType, timeKind, entity string, score int, rawObject string) {
		t.Helper()
		if err := writer.Write(timeline.Event{
			EventID: eventID, ObjectID: objectID, Ts: start, TsPrecision: "second", TimeKind: timeKind,
			ObjectType: objectType, Title: objectType + " title", Entity: entity, RawObject: rawObject, Score: score,
			Hostname: hostname, ScanID: scanID, SourceFile: sourceFile,
		}); err != nil {
			t.Fatalf("write %q: %v", eventID, err)
		}
	}
	httpd := processFixture{pid: 5008, image: `C:\xampp\apache\bin\httpd.exe`, created: "2026-08-03T20:00:00Z"}
	other := processFixture{pid: 10, image: explorerExe, created: "2026-08-03T19:00:00Z"}
	// Host A: two processes, one with two rows.
	write("a-httpd-image", "a-httpd", "Host-A", "scan-a", "a.jsonl", "process", "IMAGE_MODIFIED", "httpd", 75, httpd.rawObject())
	write("a-httpd-created", "a-httpd", "Host-A", "scan-a", "a.jsonl", "process", "CREATED", "httpd", 75, httpd.rawObject())
	write("a-explorer", "a-explorer", "Host-A", "scan-a", "a.jsonl", "process", "CREATED", "explorer", 0, other.rawObject())
	// What the same scan holds for the image, in whatever case the path has.
	write("a-file-1", "a-file", "Host-A", "scan-a", "a.jsonl", "file", "MODIFIED", `c:\xampp\apache\bin\HTTPD.exe`, 60, `{}`)
	write("a-file-2", "a-file", "Host-A", "scan-a", "a.jsonl", "file", "CREATED", `C:\xampp\apache\bin\httpd.exe`, 80, `{}`)
	write("a-start", "a-start", "Host-A", "scan-a", "a.jsonl", "process start", "START_TIMES", `C:\xampp\apache\bin\httpd.exe`, 0, `{}`)
	write("a-service-1", "a-service-1", "Host-A", "scan-a", "a.jsonl", "Windows service", "MODIFIED", `C:\xampp\apache\bin\httpd.exe`, 0, `{}`)
	write("a-service-2", "a-service-2", "Host-A", "scan-a", "a.jsonl", "Windows service", "MODIFIED", `C:\xampp\apache\bin\httpd.exe`, 0, `{}`)
	write("a-elsewhere", "a-elsewhere", "Host-A", "scan-a", "a.jsonl", "file", "MODIFIED", `C:\xampp\apache\bin\other.exe`, 99, `{}`)
	// Host B runs the same image and has its file too.
	write("b-httpd", "b-httpd", "host-b", "scan-b", "b.jsonl", "process", "CREATED", "httpd", 40, httpd.rawObject())
	write("b-file", "b-file", "host-b", "scan-b", "b.jsonl", "file", "MODIFIED", `C:\xampp\apache\bin\httpd.exe`, 95, `{}`)
	// An audit trail names neither host nor scan: its file is the scan.
	write("c-proc", "c-proc", "", "", "c_audit.jsonl", "process", "CREATED", "explorer", 0, other.rawObject())
	if err := writer.Flush(); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	systems, truncated, err := engine.ListSystemsContext(t.Context())
	if err != nil || truncated {
		t.Fatalf("ListSystemsContext() = truncated %t, error %v", truncated, err)
	}
	// The highest score first; the process event is the start row of the
	// process with the highest score.
	wantSystems := []SystemScan{
		{Key: "host-a|scan-a|", Hostname: "Host-A", ScanID: "scan-a", Rows: 9, MaxScore: 99, ProcessCount: 2, ProcessEventID: "a-httpd-created"},
		{Key: "host-b|scan-b|", Hostname: "host-b", ScanID: "scan-b", Rows: 2, MaxScore: 95, ProcessCount: 1, ProcessEventID: "b-httpd"},
		{Key: "||c_audit.jsonl", SourceFile: "c_audit.jsonl", Rows: 1, MaxScore: 0, ProcessCount: 1, ProcessEventID: "c-proc"},
	}
	if !reflect.DeepEqual(systems, wantSystems) {
		t.Fatalf("systems = %+v\nwant    %+v", systems, wantSystems)
	}
	// A tree names its scan by the same key, whichever row opens it.
	for _, system := range systems {
		tree, err := engine.GetProcessTreeContext(t.Context(), system.ProcessEventID)
		if err != nil || tree.ScanKey != system.Key {
			t.Fatalf("tree of %q: scan key %q, error %v", system.Key, tree.ScanKey, err)
		}
	}

	detail, err := engine.GetProcessDetailContext(t.Context(), "a-httpd-created")
	if err != nil {
		t.Fatalf("GetProcessDetailContext() error = %v", err)
	}
	wantRelated := []ProcessRelatedGroup{
		{ObjectType: "file", Objects: 1, Rows: 2, MaxScore: 80, EventID: "a-file-2", Title: "file title"},
		{ObjectType: "Windows service", Objects: 2, Rows: 2, MaxScore: 0, EventID: detail.relatedEventID("Windows service"), Title: "Windows service title"},
		{ObjectType: "process start", Objects: 1, Rows: 1, MaxScore: 0, EventID: "a-start", Title: "process start title"},
	}
	if !reflect.DeepEqual(detail.Related, wantRelated) {
		t.Fatalf("related = %+v\nwant      %+v", detail.Related, wantRelated)
	}
	if detail.EventID != "a-httpd-created" || detail.PID == nil || *detail.PID != 5008 {
		t.Fatalf("detail = %+v", detail)
	}

	if _, err := engine.GetProcessDetailContext(t.Context(), "a-file-1"); !errors.Is(err, ErrProcessTreePivotNotProcess) {
		t.Fatalf("file error = %v, want ErrProcessTreePivotNotProcess", err)
	}
	if _, err := engine.GetProcessDetailContext(t.Context(), "missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing event error = %v, want sql.ErrNoRows", err)
	}
}

// relatedEventID returns the event a group names: with equal scores either
// object's event is a valid choice.
func (d *ProcessDetail) relatedEventID(objectType string) string {
	for _, group := range d.Related {
		if group.ObjectType == objectType {
			return group.EventID
		}
	}
	return ""
}
