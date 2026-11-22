package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// systemTreeFixture writes two Windows hosts, a Linux audit trail without a
// host, and returns an engine on them.
func systemTreeFixture(t *testing.T) *DuckDBEngine {
	t.Helper()
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	start := time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC)
	count := 0
	write := func(host, objectType, entity string, score int, rawObject string) {
		t.Helper()
		count++
		scanID, file := "scan-"+strings.ToLower(host), strings.ToLower(host)+".jsonl"
		if host == "" {
			scanID, file = "", "linux_audit.jsonl"
		}
		// One object per path and type, as THOR logs one object with a row
		// for each of its timestamps.
		objectID := fmt.Sprintf("%s|%s|%s", host, objectType, strings.ToLower(entity+rawObject))
		if err := writer.Write(timeline.Event{
			EventID: fmt.Sprintf("e%02d", count), ObjectID: objectID, Ts: start, TsPrecision: "second", TimeKind: "MODIFIED",
			ObjectType: objectType, Title: objectType, Entity: entity, RawObject: rawObject, Score: score,
			Hostname: host, ScanID: scanID, SourceFile: file,
		}); err != nil {
			t.Fatalf("write %q: %v", entity, err)
		}
	}
	// Host A: a web shell folder, its file with two rows, the same path in
	// another casing, and other object types that name a path.
	write("HOST-A", "file", `C:\xampp\htdocs\shell.php`, 70, `{}`)                                                              // e01
	write("HOST-A", "file", `C:\xampp\htdocs\shell.php`, 70, `{}`)                                                              // e02
	write("HOST-A", "MFT entry", `c:\XAMPP\htdocs\shell.php`, 0, `{}`)                                                          // e03
	write("HOST-A", "file", `C:\xampp\htdocs\test.exe`, 84, `{}`)                                                               // e04
	write("HOST-A", "process start", `C:\xampp\htdocs\test.exe`, 0, `{}`)                                                       // e05
	write("HOST-A", "file", `C:\xampp\htdocs`, 0, `{}`)                                                                         // e06
	write("HOST-A", "file", `C:\xampp\readme.txt`, 0, `{}`)                                                                     // e07
	write("HOST-A", "file", `C:\Windows\System32\cmd.exe`, 0, `{}`)                                                             // e08
	write("HOST-A", "Windows service", `C:\WINDOWS\System32\svc.exe`, 50, `{"key":"System\\CurrentControlSet\\Services\\Svc"}`) // e09
	write("HOST-A", "file", `D:\`, 0, `{}`)                                                                                     // e10
	// What is no file path: a command line, a quoted path, a URL.
	write("HOST-A", "process", `C:\xampp\htdocs\test.exe -run`, 90, `{"pid":4}`) // e11
	write("HOST-A", "autorun entry", `"C:\Tools\a.exe" --x`, 0, `{}`)            // e12
	write("HOST-A", "web page visit", `https://example.org/`, 0, `{}`)           // e13
	// Its registry: a key, a value below it, a service, and a key without a path.
	write("HOST-A", "registry key", `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`, 85, `{"key":"SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Run"}`) // e14
	write("HOST-A", "registry value", `x`, 60, `{"key":"\\Software\\Microsoft\\Windows\\CurrentVersion\\Run\\Updater"}`)                                // e15
	write("HOST-A", "registry key", `empty`, 0, `{"key":""}`)                                                                                           // e16
	// Host B has the same paths.
	write("HOST-B", "file", `C:\xampp\htdocs\shell.php`, 20, `{}`)      // e17
	write("HOST-B", "registry key", `r`, 0, `{"key":"SYSTEM\\Select"}`) // e18
	// A Linux audit trail: case matters, and "/" is a directory of its own.
	write("", "file", `/`, 0, `{}`)            // e19
	write("", "file", `/etc/passwd`, 0, `{}`)  // e20
	write("", "file", `/etc/Passwd`, 40, `{}`) // e21
	write("", "file", `/tmp/x/`, 0, `{}`)      // e22
	if err := writer.Flush(); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	t.Cleanup(func() { engine.Close() })
	return engine
}

const (
	hostAKey = "host-a|scan-host-a|"
	hostBKey = "host-b|scan-host-b|"
	linuxKey = "||linux_audit.jsonl"
)

// treeOutline writes a level as "name [objects types score] (descendants, max score)".
func treeOutline(level *SystemTreeLevel) []string {
	lines := make([]string, 0, len(level.Nodes))
	for _, node := range level.Nodes {
		line := node.Name
		if node.Objects > 0 {
			line += fmt.Sprintf(" [%d %s %v %s]", node.Objects, strings.Join(node.Types, "+"), node.Score, node.EventID)
		}
		if node.Descendants > 0 {
			line += fmt.Sprintf(" (%d below, max %v)", node.Descendants, node.MaxScore)
		}
		lines = append(lines, line)
	}
	return lines
}

func systemLevel(t *testing.T, engine *DuckDBEngine, q SystemTreeQuery) *SystemTreeLevel {
	t.Helper()
	level, err := engine.GetSystemTreeLevelContext(t.Context(), q)
	if err != nil {
		t.Fatalf("GetSystemTreeLevelContext(%+v) error = %v", q, err)
	}
	return level
}

func assertLevel(t *testing.T, level *SystemTreeLevel, want ...string) {
	t.Helper()
	if got := treeOutline(level); !reflect.DeepEqual(got, want) {
		t.Fatalf("level =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestFileTreeLevelsOfAWindowsScan(t *testing.T) {
	engine := systemTreeFixture(t)

	roots := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: hostAKey})
	// The drive that THOR logged as an object of its own has no children.
	assertLevel(t, roots, "C: (6 below, max 84)", "D: [1 file 0 e10]")
	if roots.Nodes[0].Path != "c:" || roots.Nodes[0].DisplayPath != "C:" || roots.Total != 2 {
		t.Fatalf("root = %+v, total %d", roots.Nodes[0], roots.Total)
	}

	// Folders first; the casing is that of the file object.
	drive := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: hostAKey, Path: "c:"})
	assertLevel(t, drive, "Windows (2 below, max 50)", "xampp (4 below, max 84)")

	xampp := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: hostAKey, Path: "c:/xampp"})
	// A folder that is an object of its own is both, and a file is a leaf.
	assertLevel(t, xampp, "htdocs [1 file 0 e06] (2 below, max 84)", "readme.txt [1 file 0 e07]")
	if got := xampp.Nodes[0]; got.Path != "c:/xampp/htdocs" || got.DisplayPath != `C:\xampp\htdocs` {
		t.Fatalf("htdocs = %+v", got)
	}

	// One entry for a path whatever its casing: two objects of the file type
	// count once each, and the event is that of the file, not of the MFT
	// entry or the process start. A command line is no path.
	htdocs := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: hostAKey, Path: "c:/xampp/htdocs"})
	if len(htdocs.Nodes) != 2 {
		t.Fatalf("htdocs level = %v", treeOutline(htdocs))
	}
	shell, test := htdocs.Nodes[0], htdocs.Nodes[1]
	if shell.Name != "shell.php" || shell.Objects != 2 || !reflect.DeepEqual(shell.Types, []string{"MFT entry", "file"}) || shell.Score != 70 || (shell.EventID != "e01" && shell.EventID != "e02") {
		t.Fatalf("shell.php = %+v", shell)
	}
	if test.Name != "test.exe" || test.Objects != 2 || test.Score != 84 || test.EventID != "e04" || test.Descendants != 0 {
		t.Fatalf("test.exe = %+v", test)
	}

	// The service's image is an entry of the folder its path names.
	system32 := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: hostAKey, Path: "c:/windows/system32"})
	assertLevel(t, system32, "cmd.exe [1 file 0 e08]", "svc.exe [1 Windows service 50 e09]")

	// A later page continues the level, with the total of the whole level.
	page := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: hostAKey, Path: "c:/xampp", Offset: 1})
	assertLevel(t, page, "readme.txt [1 file 0 e07]")
	if page.Total != 2 {
		t.Fatalf("page total = %d, want 2", page.Total)
	}

	// A minimum score keeps the entries that reach it, at or below them.
	for _, minScore := range []int{1, 84} {
		scored := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: hostAKey, Path: "c:/xampp", MinScore: minScore})
		assertLevel(t, scored, "htdocs [1 file 0 e06] (2 below, max 84)")
	}
	if above := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: hostAKey, Path: "c:/xampp", MinScore: 85}); len(above.Nodes) != 0 || above.Total != 0 {
		t.Fatalf("level above every score = %v", treeOutline(above))
	}

	// The other host has its own tree.
	other := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: hostBKey, Path: "c:/xampp/htdocs"})
	assertLevel(t, other, "shell.php [1 file 20 e17]")
}

func TestFileTreeLevelsOfALinuxScan(t *testing.T) {
	engine := systemTreeFixture(t)

	roots := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: linuxKey})
	assertLevel(t, roots, "/ [1 file 0 e19] (3 below, max 40)")
	if roots.Nodes[0].Path != "/" || roots.Nodes[0].DisplayPath != "/" {
		t.Fatalf("root = %+v", roots.Nodes[0])
	}
	top := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: linuxKey, Path: "/"})
	assertLevel(t, top, "etc (2 below, max 40)", "tmp (1 below, max 0)")
	// Two names that differ in case are two files; a trailing slash is none.
	etc := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: linuxKey, Path: "/etc"})
	assertLevel(t, etc, "Passwd [1 file 40 e21]", "passwd [1 file 0 e20]")
	if etc.Nodes[0].Path != "/etc/Passwd" || etc.Nodes[0].DisplayPath != "/etc/Passwd" {
		t.Fatalf("Passwd = %+v", etc.Nodes[0])
	}
	tmp := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: linuxKey, Path: "/tmp"})
	assertLevel(t, tmp, "x [1 file 0 e22]")
}

func TestRegistryTreeLevels(t *testing.T) {
	engine := systemTreeFixture(t)

	// The roots are what THOR writes first in a key, whatever its casing; a
	// key without a path is no entry.
	roots := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeRegistry, ScanKey: hostAKey})
	assertLevel(t, roots, "SOFTWARE (2 below, max 85)", "System (1 below, max 50)")

	run := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeRegistry, ScanKey: hostAKey, Path: `software\microsoft\windows\currentversion`})
	assertLevel(t, run, "Run [1 registry key 85 e14] (1 below, max 85)")
	values := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeRegistry, ScanKey: hostAKey, Path: run.Nodes[0].Path})
	assertLevel(t, values, "Updater [1 registry value 60 e15]")
	if values.Nodes[0].DisplayPath != `Software\Microsoft\Windows\CurrentVersion\Run\Updater` {
		t.Fatalf("value = %+v", values.Nodes[0])
	}

	services := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeRegistry, ScanKey: hostAKey, Path: `system\currentcontrolset\services`})
	assertLevel(t, services, "Svc [1 Windows service 50 e09]")
}

func TestSystemTreeSearchFindsPathsAtAnyLevel(t *testing.T) {
	engine := systemTreeFixture(t)

	found := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: hostAKey, Search: "HTDOCS"})
	// The highest score first, each with its whole path as its name.
	assertLevel(t, found,
		`C:\xampp\htdocs\test.exe [2 file+process start 84 e04]`,
		`C:\xampp\htdocs\shell.php [2 MFT entry+file 70 `+found.Nodes[1].EventID+`]`,
		`C:\xampp\htdocs [1 file 0 e06]`,
	)
	if found.Total != 3 || found.Nodes[0].Path != "c:/xampp/htdocs/test.exe" {
		t.Fatalf("found = total %d, first %+v", found.Total, found.Nodes[0])
	}
	// A path is found with the separator of the log and with a slash.
	for _, text := range []string{`XAMPP\htdocs\test`, "xampp/htdocs/test"} {
		typed := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: hostAKey, Search: text})
		assertLevel(t, typed, `C:\xampp\htdocs\test.exe [2 file+process start 84 e04]`)
	}
	rest := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: hostAKey, Search: "htdocs", Offset: 2})
	assertLevel(t, rest, `C:\xampp\htdocs [1 file 0 e06]`)
	if rest.Total != 3 {
		t.Fatalf("search page total = %d, want 3", rest.Total)
	}
	scored := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: hostAKey, Search: "htdocs", MinScore: 1})
	if len(scored.Nodes) != 2 {
		t.Fatalf("scored search = %v", treeOutline(scored))
	}
	assertLevel(t, systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: hostAKey, Search: "htdocs", MinScore: 71}),
		`C:\xampp\htdocs\test.exe [2 file+process start 84 e04]`)
	keys := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeRegistry, ScanKey: hostAKey, Search: "currentversion\\run"})
	assertLevel(t, keys,
		`SOFTWARE\Microsoft\Windows\CurrentVersion\Run [1 registry key 85 e14]`,
		`Software\Microsoft\Windows\CurrentVersion\Run\Updater [1 registry value 60 e15]`,
	)
	if none := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: linuxKey, Search: "htdocs"}); len(none.Nodes) != 0 || none.Total != 0 {
		t.Fatalf("search in another scan = %v", treeOutline(none))
	}

	if _, err := engine.GetSystemTreeLevelContext(t.Context(), SystemTreeQuery{Kind: "mutexes", ScanKey: hostAKey}); !errors.Is(err, ErrSystemTreeKind) {
		t.Fatalf("unknown kind error = %v, want ErrSystemTreeKind", err)
	}
}

func TestSystemLocationOfAnEvent(t *testing.T) {
	engine := systemTreeFixture(t)
	for eventID, want := range map[string]SystemLocation{
		"e03": {ScanKey: hostAKey, Kind: SystemTreeFiles, Path: "c:/xampp/htdocs/shell.php", DisplayPath: `c:\XAMPP\htdocs\shell.php`},
		"e09": {ScanKey: hostAKey, Kind: SystemTreeFiles, Path: "c:/windows/system32/svc.exe", DisplayPath: `C:\WINDOWS\System32\svc.exe`},
		"e11": {ScanKey: hostAKey, Kind: SystemTreeProcesses},
		"e15": {ScanKey: hostAKey, Kind: SystemTreeRegistry, Path: `software\microsoft\windows\currentversion\run\updater`, DisplayPath: `Software\Microsoft\Windows\CurrentVersion\Run\Updater`},
		// A key without a path, and an object type of no tree.
		"e16": {ScanKey: hostAKey},
		"e13": {ScanKey: hostAKey},
		"e19": {ScanKey: linuxKey, Kind: SystemTreeFiles, Path: "/", DisplayPath: "/"},
		"e21": {ScanKey: linuxKey, Kind: SystemTreeFiles, Path: "/etc/Passwd", DisplayPath: "/etc/Passwd"},
	} {
		got, err := engine.GetSystemLocationContext(t.Context(), eventID, false)
		if err != nil || *got != want {
			t.Errorf("location of %s = %+v, error %v; want %+v", eventID, got, err, want)
		}
	}
	if _, err := engine.GetSystemLocationContext(t.Context(), "missing", false); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing event error = %v, want sql.ErrNoRows", err)
	}
}

func TestListSystemsDropsRowsThatLackTheIdentityOfTheirFile(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC)
	for index, row := range []struct{ host, scan, file string }{
		{"web01", "S-1", "web01.jsonl"},
		{"web01", "S-1", "web01-part2.jsonl"},
		// A line THOR wrote before it knew its scan ID, and one without a host.
		{"web01", "", "web01.jsonl"},
		{"", "", "web01.jsonl"},
		// A file whose rows never name a scan is a scan of its own.
		{"db01", "", "db01.jsonl"},
	} {
		if err := writer.Write(timeline.Event{
			EventID: fmt.Sprintf("e%d", index), ObjectID: fmt.Sprintf("o%d", index), Ts: start, TsPrecision: "second",
			TimeKind: "MODIFIED", ObjectType: "file", Entity: `C:\a`, Score: index,
			Hostname: row.host, ScanID: row.scan, SourceFile: row.file,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatal(err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()

	systems, truncated, err := engine.ListSystemsContext(t.Context())
	if err != nil || truncated {
		t.Fatalf("ListSystemsContext() = truncated %t, error %v", truncated, err)
	}
	want := []SystemScan{
		{Key: "db01||db01.jsonl", Hostname: "db01", SourceFile: "db01.jsonl", Rows: 1, MaxScore: 4},
		{Key: "web01|S-1|", Hostname: "web01", ScanID: "S-1", Rows: 2, MaxScore: 1},
	}
	if !reflect.DeepEqual(systems, want) {
		t.Fatalf("systems = %+v\nwant    %+v", systems, want)
	}
}

func TestFileTreePlacesPathsFromInsideObjectsAndMarksReferencedOnes(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	start := time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC)
	count := 0
	write := func(objectType, entity string, score int, rawObject string) {
		t.Helper()
		count++
		if err := writer.Write(timeline.Event{
			EventID: fmt.Sprintf("e%02d", count), ObjectID: fmt.Sprintf("o%02d", count), Ts: start, TsPrecision: "second",
			TimeKind: "MODIFIED", ObjectType: objectType, Title: objectType, Entity: entity, RawObject: rawObject, Score: score,
			Hostname: "HOST-A", ScanID: "scan-a", SourceFile: "a.jsonl",
		}); err != nil {
			t.Fatalf("write %q: %v", entity, err)
		}
	}
	// A running program with its file, and what else names that file.
	write("file", `C:\Tools\agent.exe`, 0, `{}`)                                                                            // e01
	write("process", `C:\Tools\agent.exe --service`, 75, `{"pid":7,"image":{"type":"file","path":"C:\\Tools\\agent.exe"}}`) // e02
	write("firewall rule", `Agent · IN · TCP`, 0, `{"path":"C:\\TOOLS\\agent.exe","name":"Agent"}`)                         // e03
	write("autorun entry", `%ProgramFiles%\agent.exe`, 0, `{"image":{"type":"file","path":"C:\\Tools\\agent.exe"}}`)        // e04
	// Paths the log has no file for: a program the shim cache remembers, a
	// process whose image THOR could not find, a folder a user browsed, a
	// share, and a PowerShell module.
	write("shim cache entry", `C:\Windows\Temp\mimikatz.exe`, 60, `{}`)                                                       // e05
	write("process", `ghost.exe`, 0, `{"pid":8,"image":{"type":"file","path":"C:\\Users\\bob\\ghost.exe"}}`)                  // e06
	write("shellbag entry", `x`, 0, `{"path":"\\{INTERNET_EXPLORER}: 088e\\E:\\\\Loot\\dump","name":"dump"}`)                 // e07
	write("network share", `Data → C:\Share`, 0, `{"name":"Data","path":"C:\\Share"}`)                                        // e08
	write("PowerShell module analysis cache module entry", `Get-X`, 0, `{"path":"C:\\Tools\\Mod\\x.psd1","command":"Get-X"}`) // e09
	// What carries no usable path: a rule for a program named by a variable,
	// a process without an image, an event log entry of whatever computer.
	write("firewall rule", `Sys · IN`, 0, `{"path":"%SystemRoot%\\system32\\svchost.exe"}`)                                    // e10
	write("process", `System`, 0, `{"pid":4}`)                                                                                 // e11
	write("eventlog entry", `Sigma rule`, 80, `{"entry":{"Image":"C:\\Users\\other\\evil.exe","NewProcessName":"C:\\x.exe"}}`) // e12
	if err := writer.Flush(); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("NewDuckDBEngine() error = %v", err)
	}
	defer engine.Close()
	key := "host-a|scan-a|"

	// One entry for the file and everything that names it; the event is the
	// file's, and the score that of the process.
	tools := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: key, Path: "c:/tools"})
	assertLevel(t, tools, "Mod (1 below, max 0)", "agent.exe [4 autorun entry+file+firewall rule+process 75 e02]")
	if tools.Nodes[1].Referenced || tools.Nodes[1].DisplayPath != `C:\Tools\agent.exe` {
		t.Fatalf("agent.exe = %+v", tools.Nodes[1])
	}

	roots := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: key})
	assertLevel(t, roots, "C: (5 below, max 75)", "E: (1 below, max 0)")
	// The shellbag's folder, without the shell's prefix and doubled backslash.
	loot := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: key, Path: "e:/loot"})
	assertLevel(t, loot, "dump [1 shellbag entry 0 e07]")
	if !loot.Nodes[0].Referenced || loot.Nodes[0].DisplayPath != `E:\Loot\dump` {
		t.Fatalf("dump = %+v", loot.Nodes[0])
	}

	// Referenced only: every path that has neither a file nor an MFT entry,
	// and the folders that lead to one.
	referenced := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: key, Path: "c:", ReferencedOnly: true})
	assertLevel(t, referenced,
		"Tools (2 below, max 75)",
		"Users (1 below, max 0)",
		"Windows (1 below, max 60)",
		"Share [1 network share 0 e08]",
	)
	if !referenced.Nodes[3].Referenced || referenced.Nodes[0].Referenced {
		t.Fatalf("referenced flags = %+v", referenced.Nodes)
	}
	inTools := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: key, Path: "c:/tools", ReferencedOnly: true})
	assertLevel(t, inTools, "Mod (1 below, max 0)")

	found := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: key, Search: ".exe", ReferencedOnly: true})
	assertLevel(t, found,
		`C:\Windows\Temp\mimikatz.exe [1 shim cache entry 60 e05]`,
		`C:\Users\bob\ghost.exe [1 process 0 e06]`,
	)
	// A search without the filter marks them.
	all := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: key, Search: ".exe"})
	marked := map[string]bool{}
	for _, node := range all.Nodes {
		marked[node.Name] = node.Referenced
	}
	if want := map[string]bool{`C:\Tools\agent.exe`: false, `C:\Windows\Temp\mimikatz.exe`: true, `C:\Users\bob\ghost.exe`: true}; !reflect.DeepEqual(marked, want) {
		t.Fatalf("marked = %v, want %v", marked, want)
	}

	// A process is in the process tree; an object that carries its path
	// inside is placed by it.
	for eventID, want := range map[string]SystemLocation{
		"e02": {ScanKey: key, Kind: SystemTreeProcesses},
		"e03": {ScanKey: key, Kind: SystemTreeFiles, Path: "c:/tools/agent.exe", DisplayPath: `C:\TOOLS\agent.exe`},
		"e07": {ScanKey: key, Kind: SystemTreeFiles, Path: "e:/loot/dump", DisplayPath: `E:\Loot\dump`},
		"e10": {ScanKey: key},
		"e12": {ScanKey: key},
	} {
		got, err := engine.GetSystemLocationContext(t.Context(), eventID, false)
		if err != nil || *got != want {
			t.Errorf("location of %s = %+v, error %v; want %+v", eventID, got, err, want)
		}
	}

	// On request a process is placed by its image; one without an image
	// stays in the process tree.
	for eventID, want := range map[string]SystemLocation{
		"e02": {ScanKey: key, Kind: SystemTreeFiles, Path: "c:/tools/agent.exe", DisplayPath: `C:\Tools\agent.exe`},
		"e11": {ScanKey: key, Kind: SystemTreeProcesses},
	} {
		got, err := engine.GetSystemLocationContext(t.Context(), eventID, true)
		if err != nil || *got != want {
			t.Errorf("file location of %s = %+v, error %v; want %+v", eventID, got, err, want)
		}
	}

	// The registry tree has no owners either.
	if registry := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeRegistry, ScanKey: key, Owner: "bob"}); len(registry.Nodes) != 0 {
		t.Fatalf("registry with an owner = %v", treeOutline(registry))
	}

	// The registry tree has no referenced entries.
	if registry := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeRegistry, ScanKey: key, ReferencedOnly: true}); len(registry.Nodes) != 0 {
		t.Fatalf("registry = %v", treeOutline(registry))
	}
}

func TestSystemTreeExtraIsBuiltOncePerQueryGeneration(t *testing.T) {
	engine := systemTreeFixture(t)
	if _, err := engine.GetSystemTreeLevelContext(t.Context(), SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: hostAKey}); err != nil {
		t.Fatal(err)
	}
	built := engine.systemTreeExtra.generation
	if built == 0 || built != engine.CurrentQueryGeneration() {
		t.Fatalf("built for generation %d, current %d", built, engine.CurrentQueryGeneration())
	}
	// A publication advances the generation, and the next level builds anew.
	if _, err := engine.CommitQueryGeneration(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.GetSystemTreeLevelContext(t.Context(), SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: hostAKey}); err != nil {
		t.Fatal(err)
	}
	if engine.systemTreeExtra.generation != engine.CurrentQueryGeneration() || engine.systemTreeExtra.generation == built {
		t.Fatalf("after a publication: built for %d, current %d", engine.systemTreeExtra.generation, engine.CurrentQueryGeneration())
	}
}

func TestFileTreeNamesOwnersAndKeepsTheFilesOfOne(t *testing.T) {
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	start := time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC)
	for index, file := range []struct{ objectType, path, owner string }{
		{"file", `C:\Users\bob\notes.txt`, `HOST\bob`},
		{"file", `C:\Users\bob\tool.exe`, `host\BOB`},
		{"file", `C:\Users\bob`, `BUILTIN\Administrators`},
		{"file", `C:\Users\alice\a.txt`, `HOST\alice`},
		{"file", `C:\Windows\win.ini`, `NT SERVICE\TrustedInstaller`},
		// An MFT entry has no owner, and neither has a file THOR could not read.
		{"MFT entry", `C:\Users\bob\notes.txt`, ""},
		{"file", `C:\Users\bob\locked.dat`, ""},
	} {
		raw := `{}`
		if file.owner != "" {
			raw = fmt.Sprintf(`{"permissions":{"owner":%q}}`, file.owner)
		}
		if err := writer.Write(timeline.Event{
			EventID: fmt.Sprintf("e%02d", index+1), ObjectID: fmt.Sprintf("o%02d", index+1), Ts: start, TsPrecision: "second",
			TimeKind: "MODIFIED", ObjectType: file.objectType, Entity: file.path, RawObject: raw,
			Hostname: "HOST", ScanID: "scan", SourceFile: "host.jsonl",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Flush(); err != nil {
		t.Fatal(err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	key := "host|scan|"
	owners := func(level *SystemTreeLevel) []string {
		named := make([]string, 0, len(level.Nodes))
		for _, node := range level.Nodes {
			named = append(named, node.Name+"="+node.Owner)
		}
		return named
	}

	// Each entry with the owner of its file object, as THOR wrote it.
	bob := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: key, Path: "c:/users/bob"})
	if got, want := owners(bob), []string{"locked.dat=", `notes.txt=HOST\bob`, `tool.exe=host\BOB`}; !reflect.DeepEqual(got, want) {
		t.Fatalf("owners = %q, want %q", got, want)
	}
	users := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: key, Path: "c:/users"})
	if got, want := owners(users), []string{"alice=", `bob=BUILTIN\Administrators`}; !reflect.DeepEqual(got, want) {
		t.Fatalf("owners of the folders = %q, want %q", got, want)
	}

	// One account's files, whatever its case and with or without the
	// computer before it, and the folders that lead to them: a folder another
	// account owns is then only a way to them.
	for _, owner := range []string{"bob", `HOST\Bob`, " BOB "} {
		roots := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: key, Owner: owner})
		assertLevel(t, roots, "C: (2 below, max 0)")
		folders := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: key, Path: "c:/users", Owner: owner})
		assertLevel(t, folders, "bob (2 below, max 0)")
		files := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: key, Path: "c:/users/bob", Owner: owner})
		assertLevel(t, files, "notes.txt [1 file 0 e01]", "tool.exe [1 file 0 e02]")
	}
	found := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: key, Search: "users", Owner: "alice"})
	if got, want := owners(found), []string{`C:\Users\alice\a.txt=HOST\alice`}; !reflect.DeepEqual(got, want) {
		t.Fatalf("search with an owner = %q, want %q", got, want)
	}
	if none := systemLevel(t, engine, SystemTreeQuery{Kind: SystemTreeFiles, ScanKey: key, Owner: "nobody"}); len(none.Nodes) != 0 {
		t.Fatalf("files of an unknown account = %v", treeOutline(none))
	}
}
