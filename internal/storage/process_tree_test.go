package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// processFixture is a process as THOR logs it.
type processFixture struct {
	pid, parentPID int64
	image          string
	created        string
	// chain is the tree field: the images of the ancestors and the process.
	chain []string
	// parentExe and parentCommand fill parent_info.
	parentExe, parentCommand string
}

func (p processFixture) rawObject() string {
	object := map[string]any{
		"type":    "process",
		"pid":     p.pid,
		"name":    processDisplayName("", p.image),
		"command": p.image + " --run",
		"owner":   `HOST\user`,
		"image":   map[string]any{"type": "file", "path": p.image},
		"parent_info": map[string]any{
			"pid": p.parentPID, "exe": p.parentExe, "command": p.parentCommand,
		},
		"created": p.created,
	}
	if p.chain != nil {
		object["tree"] = p.chain
	}
	data, err := json.Marshal(object)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func (p processFixture) record(t *testing.T, pivot bool) processTreeRecord {
	t.Helper()
	object, ok := parseProcessTreeObject(p.rawObject())
	if !ok {
		t.Fatalf("fixture process %d does not parse", p.pid)
	}
	return processTreeRecord{
		object:   object,
		objectID: fmt.Sprintf("object-%d", p.pid),
		eventID:  fmt.Sprintf("event-%d", p.pid),
		timeKind: "CREATED",
		isPivot:  pivot,
	}
}

// buildFixtureTree builds the tree of processes with the process pivotPID as
// pivot.
func buildFixtureTree(t *testing.T, pivotPID int64, processes ...processFixture) *ProcessTree {
	t.Helper()
	records := make([]processTreeRecord, 0, len(processes))
	for _, process := range processes {
		records = append(records, process.record(t, process.pid == pivotPID))
	}
	return buildProcessTree(records)
}

// outline renders a tree as one line per node: indentation, the PID or "-",
// the name, the relation, and the marks of a node that is not a logged
// process or whose parent is inferred.
func outline(nodes []ProcessTreeNode) string {
	var lines []string
	for _, node := range nodes {
		pid := "-"
		if node.PID != nil {
			pid = fmt.Sprint(*node.PID)
		}
		line := strings.Repeat("  ", node.Depth) + pid + " " + node.Name + " " + node.Relation
		if node.Source != ProcessSourceObject {
			line += " [" + node.Source + "]"
		}
		if node.ParentInferred {
			line += " [inferred]"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func assertOutline(t *testing.T, nodes []ProcessTreeNode, want ...string) {
	t.Helper()
	if got := outline(nodes); got != strings.Join(want, "\n") {
		t.Fatalf("tree =\n%s\nwant\n%s", got, strings.Join(want, "\n"))
	}
}

const (
	explorerExe = `C:\Windows\explorer.exe`
	xamppExe    = `C:\xampp\xampp-control.exe`
	httpdExe    = `C:\xampp\apache\bin\httpd.exe`
	cmdExe      = `C:\Windows\System32\cmd.exe`
	testExe     = `C:\xampp\htdocs\test.exe`
	wininitExe  = `C:\Windows\System32\wininit.exe`
	servicesExe = `C:\Windows\System32\services.exe`
	svchostExe  = `C:\Windows\System32\svchost.exe`
)

func TestBuildProcessTreeLinksLoggedProcessesAndNamesRelations(t *testing.T) {
	tree := buildFixtureTree(t, 30,
		processFixture{pid: 10, image: explorerExe, created: "2026-08-03T20:00:00+02:00", chain: []string{explorerExe}},
		processFixture{pid: 20, parentPID: 10, image: xamppExe, created: "2026-08-03T20:01:00+02:00", chain: []string{explorerExe, xamppExe}},
		// Siblings are ordered by start time, not by PID.
		processFixture{pid: 31, parentPID: 20, image: httpdExe, created: "2026-08-03T20:02:00+02:00", chain: []string{explorerExe, xamppExe, httpdExe}},
		processFixture{pid: 30, parentPID: 20, image: cmdExe, created: "2026-08-03T20:03:00+02:00", chain: []string{explorerExe, xamppExe, cmdExe}},
		processFixture{pid: 40, parentPID: 30, image: testExe, created: "2026-08-03T20:04:00+02:00", chain: []string{explorerExe, xamppExe, cmdExe, testExe}},
		processFixture{pid: 50, parentPID: 40, image: cmdExe, created: "2026-08-03T20:05:00+02:00", chain: []string{explorerExe, xamppExe, cmdExe, testExe, cmdExe}},
		processFixture{pid: 60, image: wininitExe, created: "2026-08-03T19:00:00+02:00", chain: []string{wininitExe}},
	)

	assertOutline(t, tree.Nodes,
		"60 wininit.exe other",
		"10 explorer.exe ancestor",
		"  20 xampp-control.exe ancestor",
		"    31 httpd.exe sibling",
		"    30 cmd.exe pivot",
		"      40 test.exe child",
		"        50 cmd.exe descendant",
	)
	if tree.ProcessCount != 7 {
		t.Fatalf("ProcessCount = %d, want 7", tree.ProcessCount)
	}
	pivot := tree.Nodes[tree.PivotNodeID-1]
	if pivot.EventID != "event-30" || pivot.ChildCount != 1 || pivot.ParentPID != 20 {
		t.Fatalf("pivot node = %#v", pivot)
	}
	if parent := tree.Nodes[pivot.ParentID-1]; parent.PID == nil || *parent.PID != 20 || parent.ChildCount != 2 {
		t.Fatalf("parent of the pivot = %#v", parent)
	}
}

// THOR does not log every process it names as a parent. The parent is then
// known from the child's parent_info, and the only logged process with the
// grandparent's chain is its parent.
func TestBuildProcessTreeFillsAParentThatHasNoObject(t *testing.T) {
	tree := buildFixtureTree(t, 50,
		processFixture{pid: 10, image: explorerExe, created: "2026-08-03T20:00:00Z", chain: []string{explorerExe}},
		processFixture{pid: 20, parentPID: 10, image: httpdExe, created: "2026-08-03T20:01:00Z", chain: []string{explorerExe, httpdExe}},
		processFixture{
			pid: 50, parentPID: 7284, image: cmdExe, created: "2026-08-03T20:03:00Z",
			chain:     []string{explorerExe, httpdExe, httpdExe, cmdExe},
			parentExe: httpdExe, parentCommand: httpdExe + " -d C:/xampp/apache",
		},
	)

	assertOutline(t, tree.Nodes,
		"10 explorer.exe ancestor",
		"  20 httpd.exe ancestor",
		"    7284 httpd.exe ancestor [parent_info] [inferred]",
		"      50 cmd.exe pivot",
	)
	filled := tree.Nodes[2]
	if filled.EventID != "" || filled.Image != httpdExe || filled.Command != httpdExe+" -d C:/xampp/apache" {
		t.Fatalf("filled parent = %#v", filled)
	}
	if tree.ProcessCount != 3 {
		t.Fatalf("ProcessCount = %d, want the 3 logged processes", tree.ProcessCount)
	}
}

func TestBuildProcessTreeSharesAnUnloggedParentAndReadsItsPIDFromTheChain(t *testing.T) {
	tree := buildFixtureTree(t, 440,
		processFixture{pid: 440, parentPID: 4, image: `C:\Windows\System32\smss.exe`, created: "2026-08-03T18:42:38Z", chain: []string{"(PID 4)", `C:\Windows\System32\smss.exe`}},
		processFixture{pid: 500, parentPID: 4, image: `C:\Windows\System32\other.exe`, created: "2026-08-03T18:42:39Z", chain: []string{"(PID 4)", `C:\Windows\System32\other.exe`}},
	)

	assertOutline(t, tree.Nodes,
		"4  ancestor [parent_info]",
		"  440 smss.exe pivot",
		"  500 other.exe sibling",
	)
}

// Several logged processes have the grandparent's chain, so none of them is
// known to be the parent: the ancestors stay nodes named by their image.
func TestBuildProcessTreeKeepsPathOnlyAncestorsWhenTheChainIsAmbiguous(t *testing.T) {
	servicesChain := []string{wininitExe, servicesExe}
	svchostChain := []string{wininitExe, servicesExe, svchostExe}
	tree := buildFixtureTree(t, 90,
		processFixture{pid: 1, image: wininitExe, created: "2026-08-03T18:00:00Z", chain: []string{wininitExe}},
		processFixture{pid: 2, parentPID: 1, image: servicesExe, created: "2026-08-03T18:00:01Z", chain: servicesChain},
		processFixture{pid: 3, parentPID: 2, image: svchostExe, created: "2026-08-03T18:00:02Z", chain: svchostChain},
		processFixture{pid: 4, parentPID: 2, image: svchostExe, created: "2026-08-03T18:00:03Z", chain: svchostChain},
		processFixture{
			pid: 90, parentPID: 80, image: cmdExe, created: "2026-08-03T19:00:00Z",
			chain: []string{wininitExe, servicesExe, svchostExe, `C:\Tools\host.exe`, cmdExe}, parentExe: `C:\Tools\host.exe`,
		},
	)

	assertOutline(t, tree.Nodes,
		"1 wininit.exe ancestor",
		"  2 services.exe ancestor",
		// The path-only svchost.exe has no start time and sorts first. Its
		// own parent is unambiguous: one services.exe has that chain.
		"    - svchost.exe ancestor [tree] [inferred]",
		"      80 host.exe ancestor [parent_info]",
		"        90 cmd.exe pivot",
		"    3 svchost.exe other",
		"    4 svchost.exe other",
	)
}

// Windows keeps the PID of a parent that exited and may hand it to another
// process. THOR's tree field does not name that process as an ancestor, and
// the tree follows THOR.
func TestBuildProcessTreeDoesNotLinkToAReusedParentPID(t *testing.T) {
	oneDrive := `C:\Program Files\Microsoft OneDrive\OneDrive.Sync.Service.exe`
	tree := buildFixtureTree(t, 3816,
		processFixture{pid: 1, image: wininitExe, created: "2026-08-22T10:00:00Z", chain: []string{wininitExe}},
		processFixture{pid: 2788, parentPID: 1, image: svchostExe, created: "2026-08-22T10:30:00Z", chain: []string{wininitExe, svchostExe}},
		processFixture{pid: 3816, parentPID: 2788, image: oneDrive, created: "2026-08-22T10:20:00Z", chain: []string{oneDrive}},
		// The chain names an ancestor, so that ancestor is kept by its image.
		processFixture{pid: 3900, parentPID: 2788, image: cmdExe, created: "2026-08-22T10:21:00Z", chain: []string{`C:\Old\launcher.exe`, cmdExe}},
	)

	assertOutline(t, tree.Nodes,
		"- launcher.exe other [tree]",
		"  3900 cmd.exe other",
		"1 wininit.exe other",
		"  2788 svchost.exe other",
		"3816 OneDrive.Sync.Service.exe pivot",
	)
	if pivot := tree.Nodes[tree.PivotNodeID-1]; pivot.ParentPID != 2788 || pivot.ParentID != 0 {
		t.Fatalf("pivot = %#v, want the recorded parent PID 2788 and no parent node", pivot)
	}
}

// Without a tree field the parent PID is all there is, so contradictory PIDs
// could link processes in a circle.
func TestBuildProcessTreeBreaksCyclesOfProcessesWithoutAChain(t *testing.T) {
	tree := buildFixtureTree(t, 10,
		processFixture{pid: 10, parentPID: 20, image: cmdExe, created: "2026-08-03T20:00:00Z"},
		processFixture{pid: 20, parentPID: 10, image: testExe, created: "2026-08-03T20:01:00Z"},
		processFixture{pid: 30, parentPID: 30, image: explorerExe, created: "2026-08-03T20:02:00Z"},
	)

	if len(tree.Nodes) != 3 {
		t.Fatalf("nodes = %d, want 3:\n%s", len(tree.Nodes), outline(tree.Nodes))
	}
	roots := 0
	for _, node := range tree.Nodes {
		if node.ParentID == 0 {
			roots++
		}
		if node.ParentID >= node.ID {
			t.Fatalf("node %d has parent %d, which does not precede it", node.ID, node.ParentID)
		}
	}
	if roots != 2 {
		t.Fatalf("roots = %d, want 2:\n%s", roots, outline(tree.Nodes))
	}
}

func TestProcessTreeSelectKeepsTheLineageAndEveryParentUnderALimit(t *testing.T) {
	tree := buildFixtureTree(t, 30,
		processFixture{pid: 60, image: wininitExe, created: "2026-08-03T19:00:00Z", chain: []string{wininitExe}},
		processFixture{pid: 61, parentPID: 60, image: servicesExe, created: "2026-08-03T19:00:01Z", chain: []string{wininitExe, servicesExe}},
		processFixture{pid: 10, image: explorerExe, created: "2026-08-03T20:00:00Z", chain: []string{explorerExe}},
		processFixture{pid: 20, parentPID: 10, image: xamppExe, created: "2026-08-03T20:01:00Z", chain: []string{explorerExe, xamppExe}},
		processFixture{pid: 31, parentPID: 20, image: httpdExe, created: "2026-08-03T20:02:00Z", chain: []string{explorerExe, xamppExe, httpdExe}},
		processFixture{pid: 30, parentPID: 20, image: cmdExe, created: "2026-08-03T20:03:00Z", chain: []string{explorerExe, xamppExe, cmdExe}},
		processFixture{pid: 40, parentPID: 30, image: testExe, created: "2026-08-03T20:04:00Z", chain: []string{explorerExe, xamppExe, cmdExe, testExe}},
		processFixture{pid: 50, parentPID: 40, image: cmdExe, created: "2026-08-03T20:05:00Z", chain: []string{explorerExe, xamppExe, cmdExe, testExe, cmdExe}},
	)

	lineage, total := tree.Select(false, 0)
	if total != 6 || len(lineage) != 6 {
		t.Fatalf("lineage = %d of %d, want the 6 related processes", len(lineage), total)
	}
	all, total := tree.Select(true, 0)
	if total != 8 || len(all) != 8 {
		t.Fatalf("all = %d of %d, want 8", len(all), total)
	}

	// Pivot and ancestors first, then the child, the descendant, the sibling.
	for limit, want := range map[int][]string{
		3: {"10 explorer.exe ancestor", "  20 xampp-control.exe ancestor", "    30 cmd.exe pivot"},
		4: {"10 explorer.exe ancestor", "  20 xampp-control.exe ancestor", "    30 cmd.exe pivot", "      40 test.exe child"},
		5: {"10 explorer.exe ancestor", "  20 xampp-control.exe ancestor", "    30 cmd.exe pivot", "      40 test.exe child", "        50 cmd.exe descendant"},
	} {
		selected, total := tree.Select(true, limit)
		if total != 8 {
			t.Fatalf("limit %d: total = %d, want 8", limit, total)
		}
		assertOutline(t, selected, want...)
	}
	selected, _ := tree.Select(true, 7)
	kept := make(map[int]bool, len(selected))
	for _, node := range selected {
		if node.ParentID != 0 && !kept[node.ParentID] {
			t.Fatalf("node %d is selected without its parent %d:\n%s", node.ID, node.ParentID, outline(selected))
		}
		kept[node.ID] = true
	}
}

func TestGetProcessTreeReadsOneScanAndOneNodePerProcess(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	start := time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC)
	write := func(eventID, hostname, scanID, timeKind string, score int, process processFixture) {
		t.Helper()
		if err := writer.Write(timeline.Event{
			EventID:     eventID,
			ObjectID:    fmt.Sprintf("%s-object-%d", hostname, process.pid),
			Ts:          start,
			TsPrecision: "second",
			TimeKind:    timeKind,
			ObjectType:  "process",
			Title:       processDisplayName("", process.image),
			Entity:      process.image,
			RawObject:   process.rawObject(),
			Score:       score,
			Hostname:    hostname,
			ScanID:      scanID,
			SourceFile:  hostname + ".jsonl",
		}); err != nil {
			t.Fatalf("write %q: %v", eventID, err)
		}
	}
	explorer := processFixture{pid: 10, image: explorerExe, created: "2026-08-03T20:00:00Z", chain: []string{explorerExe}}
	cmd := processFixture{pid: 30, parentPID: 10, image: cmdExe, created: "2026-08-03T20:03:00Z", chain: []string{explorerExe, cmdExe}}
	test := processFixture{pid: 40, parentPID: 30, image: testExe, created: "2026-08-03T20:04:00Z", chain: []string{explorerExe, cmdExe, testExe}}
	// A process has a row per timestamp; the pivot is one that is not the
	// start time.
	write("a-explorer-created", "host-a", "scan-a", "CREATED", 0, explorer)
	write("a-explorer-image", "host-a", "scan-a", "IMAGE_MODIFIED", 0, explorer)
	write("a-cmd-created", "host-a", "scan-a", "CREATED", 70, cmd)
	write("a-cmd-image", "host-a", "scan-a", "IMAGE_CREATED", 70, cmd)
	write("a-test-image", "host-a", "scan-a", "IMAGE_CREATED", 89, test)
	write("a-test-created", "host-a", "scan-a", "CREATED", 89, test)
	// The same PIDs on another host, and in an earlier scan of the same host.
	write("b-explorer", "host-b", "scan-b", "CREATED", 0, processFixture{pid: 10, image: `C:\Other\host-b.exe`, created: "2026-08-03T20:00:00Z"})
	write("b-child", "host-b", "scan-b", "CREATED", 0, processFixture{pid: 77, parentPID: 30, image: `C:\Other\child-b.exe`, created: "2026-08-03T20:00:00Z"})
	write("a-earlier-scan", "host-a", "scan-earlier", "CREATED", 0, processFixture{pid: 78, parentPID: 30, image: `C:\Other\earlier.exe`, created: "2026-08-01T20:00:00Z"})
	// Neither a process without a PID nor another object type is a node.
	if err := writer.Write(timeline.Event{
		EventID: "a-no-pid", ObjectID: "no-pid", Ts: start, TsPrecision: "second", TimeKind: "CREATED",
		ObjectType: "process", RawObject: `{"type":"process","name":"ghost.exe"}`,
		Hostname: "host-a", ScanID: "scan-a", SourceFile: "host-a.jsonl",
	}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Write(timeline.Event{
		EventID: "a-file", ObjectID: "file", Ts: start, TsPrecision: "second", TimeKind: "CREATED",
		ObjectType: "file", RawObject: `{"type":"file","path":"C:\\x","pid":99}`,
		Hostname: "host-a", ScanID: "scan-a", SourceFile: "host-a.jsonl",
	}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Flush(); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}

	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()

	tree, err := engine.GetProcessTreeContext(t.Context(), "a-cmd-image")
	if err != nil {
		t.Fatalf("GetProcessTreeContext() error = %v", err)
	}
	assertOutline(t, tree.Nodes,
		"10 explorer.exe ancestor",
		"  30 cmd.exe pivot",
		"    40 test.exe child",
	)
	if tree.ProcessCount != 3 || tree.Truncated || tree.Pivot.EventID != "a-cmd-image" {
		t.Fatalf("tree = count %d, truncated %t, pivot %q", tree.ProcessCount, tree.Truncated, tree.Pivot.EventID)
	}
	wantEvents := []string{"a-explorer-created", "a-cmd-image", "a-test-created"}
	wantScores := []float64{0, 70, 89}
	for index, node := range tree.Nodes {
		if node.EventID != wantEvents[index] || node.Score != wantScores[index] {
			t.Fatalf("node %d = event %q score %v, want %q and %v", index, node.EventID, node.Score, wantEvents[index], wantScores[index])
		}
	}

	if _, err := engine.GetProcessTreeContext(t.Context(), "a-file"); !errors.Is(err, ErrProcessTreePivotNotProcess) {
		t.Fatalf("file pivot error = %v, want ErrProcessTreePivotNotProcess", err)
	}
	if _, err := engine.GetProcessTreeContext(t.Context(), "a-no-pid"); !errors.Is(err, ErrProcessTreePivotMissingPID) {
		t.Fatalf("pivot without PID error = %v, want ErrProcessTreePivotMissingPID", err)
	}
	if _, err := engine.GetProcessTreeContext(t.Context(), "missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing pivot error = %v, want sql.ErrNoRows", err)
	}
}

func TestParseProcessTreeObjectReadsAPIDWrittenAsText(t *testing.T) {
	object, ok := parseProcessTreeObject(`{"pid":"812","parent_info":{"pid":" 4 "},"image":{"path":"C:\\a.exe"}}`)
	if !ok || !object.PID.valid || object.PID.value != 812 || object.ParentInfo.PID.value != 4 {
		t.Fatalf("object = %#v, ok = %t", object, ok)
	}
	object, ok = parseProcessTreeObject(`{"pid":"n/a","name":"x"}`)
	if !ok || object.PID.valid || object.Name != "x" {
		t.Fatalf("object with an unreadable PID = %#v, ok = %t", object, ok)
	}
	if _, ok := parseProcessTreeObject("not json"); ok {
		t.Fatal("text that is no JSON parsed as a process")
	}
}

func TestParseProcessTreeObjectToleratesFieldsOfAnotherType(t *testing.T) {
	// An image written as a plain path, and a name and a tree of another type
	// than THOR 11 writes: the PID and the image still place the process.
	object, ok := parseProcessTreeObject(`{"pid":7,"name":12,"image":"C:\\Tools\\a.exe","tree":"C:\\Tools\\a.exe","parent_info":{"pid":3}}`)
	if !ok || object.PID.value != 7 || object.Image.Path != `C:\Tools\a.exe` || object.ParentInfo.PID.value != 3 || object.Name != "" || object.Tree != nil {
		t.Fatalf("object = %#v, ok = %t", object, ok)
	}
	object, ok = parseProcessTreeObject(`{"pid":8,"image":{"type":"file","path":"/usr/sbin/sshd"}}`)
	if !ok || object.Image.Path != "/usr/sbin/sshd" {
		t.Fatalf("object = %#v, ok = %t", object, ok)
	}
}
