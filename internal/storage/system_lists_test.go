package storage

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// systemListFixture writes the objects of two hosts that the lists show.
func systemListFixture(t *testing.T) *DuckDBEngine {
	t.Helper()
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatalf("NewParquetWriter() error = %v", err)
	}
	start := time.Date(2026, 8, 3, 18, 0, 0, 0, time.UTC)
	count := 0
	write := func(host, objectID, objectType, timeKind string, score int, rawObject string) {
		t.Helper()
		count++
		if err := writer.Write(timeline.Event{
			EventID: fmt.Sprintf("e%02d", count), ObjectID: host + ":" + objectID, Ts: start, TsPrecision: "second",
			TimeKind: timeKind, ObjectType: objectType, Title: objectType, Entity: objectID, RawObject: rawObject, Score: score,
			Hostname: host, ScanID: "scan-" + host, SourceFile: host + ".jsonl",
		}); err != nil {
			t.Fatalf("write %q: %v", objectID, err)
		}
	}
	// A service with a row for each of two timestamps, and one of systemd.
	write("a", "svc-bits", "Windows service", "MODIFIED", 0, `{"key":"System\\CurrentControlSet\\Services\\BITS","key_name":"BITS","service_name":"Background Transfer","start_type":"ONDEMAND_START","service_type":"Share Process","user":"LocalSystem","modified":"2026-08-03T11:12:28+02:00","image":{"path":"C:\\Windows\\System32\\qmgr.dll"}}`)       // e01
	write("a", "svc-bits", "Windows service", "IMAGE_MODIFIED", 0, `{"key":"System\\CurrentControlSet\\Services\\BITS","key_name":"BITS","service_name":"Background Transfer","start_type":"ONDEMAND_START","service_type":"Share Process","user":"LocalSystem","modified":"2026-08-03T11:12:28+02:00","image":{"path":"C:\\Windows\\System32\\qmgr.dll"}}`) // e02
	write("a", "svc-evil", "Windows service", "MODIFIED", 80, `{"key":"System\\CurrentControlSet\\Services\\oxhgad","key_name":"oxhgad","start_type":"AUTO_START","user":"LocalSystem","image":{"path":"C:\\Windows\\Temp\\x.exe"}}`)                                                                                                                        // e03
	write("a", "unit-ssh", "systemd service", "MODIFIED", 0, `{"command":"/usr/sbin/sshd -D","run_as_user":"root","unit":{"path":"/usr/lib/systemd/system/ssh.service"}}`)                                                                                                                                                                                   // e04
	// A process that listens and serves one client, with a row for its start
	// and one for its image; a process without sockets.
	httpd := `{"pid":5008,"name":"httpd.exe","owner":"HOST\\web","image":{"path":"C:\\xampp\\apache\\bin\\httpd.exe"},"connections":[{"status":"LISTEN","ip":"0.0.0.0","port":80,"remote_ip":"0.0.0.0","protocol":"tcp"},{"status":"ESTABLISHED","ip":"10.0.0.5","port":80,"remote_ip":"203.0.113.7","remote_port":51000,"protocol":"TCP"}]}`
	write("a", "proc-httpd", "process", "IMAGE_MODIFIED", 75, httpd)                                                                                                                                                                            // e05
	write("a", "proc-httpd", "process", "CREATED", 75, httpd)                                                                                                                                                                                   // e06
	write("a", "proc-idle", "process", "CREATED", 0, `{"pid":4,"name":"System","connections":[]}`)                                                                                                                                              // e07
	write("a", "fw-1", "firewall rule", "UNTIMED", 0, `{"name":"Agent","path":"C:\\Tools\\agent.exe","inbound":true,"allow":false,"enabled":true,"protocol":"TCP","local_ports":["80","443"],"remote_ports":null,"remote_ips":["10.0.0.0/8"]}`) // e08
	write("a", "user-admin", "Windows user", "UNTIMED", 0, `{"user":"Administrator","full_name":"","is_admin":true,"active":false,"last_logon":"2026-08-03T10:41:29+02:00","num_logons":1,"comment":"built-in"}`)                               // e09
	write("a", "user-root", "Unix user", "UNTIMED", 50, `{"name":"root","uid":"0","home":"/root","shell":"/bin/bash"}`)                                                                                                                         // e10
	write("a", "task-1", "scheduled task", "LASTRUN", 0, `{"name":"Updater","path":"C:\\Windows\\System32\\tasks\\Updater","commands":["C:\\u.exe /silent","second"],"user":"SYSTEM","enabled":true,"last_run":"2026-08-06T11:14:57+02:00"}`)   // e11
	write("a", "task-2", "registry scheduled task", "CREATED", 0, "{\"path\":\"\\\\Microsoft\\\\Windows\\\\Task\\u0000\",\"last_run\":\"2026-08-03T09:34:00+02:00\"}")                                                                          // e12
	write("a", "start-1", "process start", "START_TIMES", 0, `{"process":"C:\\Windows\\System32\\wermgr.exe","start_times":["2026-07-20T10:35:31Z","2026-08-03T07:34:47Z"]}`)                                                                   // e13
	write("a", "shim-1", "shim cache entry", "TIMESTAMP", 0, `{"timestamp":"2026-08-03T09:35:34+02:00","exec_flag":false,"path":"C:\\Windows\\Temp\\mimikatz.exe"}`)                                                                            // e14
	write("a", "bag-1", "shellbag entry", "ACCESSED", 0, `{"path":"\\{INTERNET_EXPLORER}: 088e\\E:\\\\Loot","name":"Loot","date_access":"2026-08-03T10:19:09+02:00"}`)                                                                          // e15
	write("a", "bag-2", "shellbag entry", "ACCESSED", 0, `{"path":"","name":"Desktop"}`)                                                                                                                                                        // e16
	// Another host has a service of its own.
	write("b", "svc-b", "Windows service", "MODIFIED", 0, `{"key_name":"OnlyOnB"}`) // e17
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

// listOutline writes each row as "event score [type] column=value …",
// leaving out the columns without a value.
func listOutline(list *SystemList) []string {
	lines := make([]string, 0, len(list.Rows))
	for _, row := range list.Rows {
		parts := []string{row.EventID, fmt.Sprint(row.Score), "[" + row.ObjectType + "]"}
		for index, cell := range row.Cells {
			if cell != nil {
				parts = append(parts, list.Columns[index].ID+"="+*cell)
			}
		}
		lines = append(lines, strings.Join(parts, " "))
	}
	return lines
}

func assertList(t *testing.T, engine *DuckDBEngine, listID string, want ...string) *SystemList {
	t.Helper()
	list, err := engine.GetSystemListContext(t.Context(), "a|scan-a|", listID, 0)
	if err != nil {
		t.Fatalf("GetSystemListContext(%q) error = %v", listID, err)
	}
	if got := listOutline(list); len(got)+len(want) > 0 && !reflect.DeepEqual(got, want) {
		t.Fatalf("%s =\n  %s\nwant\n  %s", listID, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	if list.Total != len(want) {
		t.Fatalf("%s total = %d, want %d", listID, list.Total, len(want))
	}
	return list
}

func TestSystemSectionsCountTheObjectsOfOneScan(t *testing.T) {
	engine := systemListFixture(t)
	sections, err := engine.ListSystemSectionsContext(t.Context(), "a|scan-a|")
	if err != nil {
		t.Fatalf("ListSystemSectionsContext() error = %v", err)
	}
	var got []string
	for _, section := range sections {
		count := "?"
		if section.Count != nil {
			count = fmt.Sprint(*section.Count)
		}
		got = append(got, fmt.Sprintf("%s/%s %s", section.Group, section.ID, count))
	}
	// In the order of the view, an object counted once whatever its rows,
	// and no list that the scan has nothing for. The sockets are counted
	// when their list is read.
	want := []string{
		"Execution/execution 2",
		"Persistence/services 3",
		"Persistence/scheduled-tasks 2",
		"Network/connections ?",
		"Network/firewall-rules 1",
		"Accounts/users 2",
		"User activity/recent 2",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sections =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}

	other, err := engine.ListSystemSectionsContext(t.Context(), "b|scan-b|")
	if err != nil || len(other) != 1 || other[0].ID != "services" || *other[0].Count != 1 {
		t.Fatalf("sections of the other host = %+v, error %v", other, err)
	}
}

func TestSystemListsHaveARowForEachObjectWithTheFieldsOfItsType(t *testing.T) {
	engine := systemListFixture(t)

	// The highest score first, then by the first column. A Windows and a
	// systemd service share the columns that both have.
	services := assertList(t, engine, "services",
		`e03 80 [Windows service] name=oxhgad image=C:\Windows\Temp\x.exe start=AUTO_START user=LocalSystem key=System\CurrentControlSet\Services\oxhgad`,
		`e01 0 [Windows service] name=BITS image=C:\Windows\System32\qmgr.dll start=ONDEMAND_START kind=Share Process user=LocalSystem modified=2026-08-03T11:12:28+02:00 display=Background Transfer key=System\CurrentControlSet\Services\BITS`,
		`e04 0 [systemd service] name=ssh.service image=/usr/sbin/sshd -D user=root key=/usr/lib/systemd/system/ssh.service`,
	)
	if services.Label != "Services" || services.Columns[0] != (SystemListColumn{ID: "name", Label: "Service", Kind: SystemListText}) || services.Columns[5].Kind != SystemListTime {
		t.Fatalf("services = %q, columns %+v", services.Label, services.Columns)
	}
	// The columns that hold an account or a file path say so.
	links := map[string]string{}
	for _, column := range services.Columns {
		if column.Link != "" {
			links[column.ID] = column.Link
		}
	}
	if want := map[string]string{"image": SystemListLinkPath, "user": SystemListLinkUser}; !reflect.DeepEqual(links, want) {
		t.Fatalf("links of the services = %v, want %v", links, want)
	}

	// One row for each socket, of the event of the process's start; a
	// listening socket has no peer, and a process without sockets no row.
	assertList(t, engine, "connections",
		`e06 75 [process] process=httpd.exe pid=5008 state=ESTABLISHED local=10.0.0.5:80 remote=203.0.113.7:51000 protocol=TCP user=HOST\web image=C:\xampp\apache\bin\httpd.exe`,
		`e06 75 [process] process=httpd.exe pid=5008 state=LISTEN local=0.0.0.0:80 protocol=TCP user=HOST\web image=C:\xampp\apache\bin\httpd.exe`,
	)

	assertList(t, engine, "firewall-rules",
		`e08 0 [firewall rule] name=Agent direction=in action=block enabled=yes protocol=TCP local_ports=80, 443 remote_ips=10.0.0.0/8 program=C:\Tools\agent.exe`,
	)
	assertList(t, engine, "users",
		`e10 50 [Unix user] user=root uid=0 home=/root shell=/bin/bash`,
		`e09 0 [Windows user] user=Administrator admin=yes active=no last_logon=2026-08-03T10:41:29+02:00 logons=1 comment=built-in`,
	)
	// The first command of a task, and a registry task's path without the
	// NUL THOR keeps at its end.
	assertList(t, engine, "scheduled-tasks",
		`e11 0 [scheduled task] name=Updater command=C:\u.exe /silent user=SYSTEM enabled=yes last_run=2026-08-06T11:14:57+02:00 file=C:\Windows\System32\tasks\Updater`,
		`e12 0 [registry scheduled task] name=\Microsoft\Windows\Task last_run=2026-08-03T09:34:00+02:00`,
	)
	assertList(t, engine, "execution",
		`e13 0 [process start] path=C:\Windows\System32\wermgr.exe time=2026-08-03T07:34:47Z starts=2`,
		`e14 0 [shim cache entry] path=C:\Windows\Temp\mimikatz.exe time=2026-08-03T09:35:34+02:00 executed=no`,
	)
	// A shellbag's folder without the shell's prefix, or its name.
	assertList(t, engine, "recent",
		`e16 0 [shellbag entry] path=Desktop`,
		`e15 0 [shellbag entry] path=E:\Loot accessed=2026-08-03T10:19:09+02:00`,
	)

	// A later page continues the order, with the total of the whole list.
	page, err := engine.GetSystemListContext(t.Context(), "a|scan-a|", "services", 2)
	if err != nil || len(page.Rows) != 1 || page.Rows[0].EventID != "e04" || page.Total != 3 {
		t.Fatalf("page from row 2 = %v, total %d, error %v", listOutline(page), page.Total, err)
	}
	if past, err := engine.GetSystemListContext(t.Context(), "a|scan-a|", "services", 3); err != nil || len(past.Rows) != 0 {
		t.Fatalf("page past the end = %v, error %v", listOutline(past), err)
	}

	// A list the scan has nothing for is empty, and an unknown one an error.
	assertList(t, engine, "ssh-keys")
	if _, err := engine.GetSystemListContext(t.Context(), "a|scan-a|", "handles", 0); !errors.Is(err, ErrSystemListUnknown) {
		t.Fatalf("unknown list error = %v, want ErrSystemListUnknown", err)
	}
}

func TestEverySystemListReadsItsColumns(t *testing.T) {
	engine := systemListFixture(t)
	seen := map[string]bool{}
	for _, spec := range systemLists {
		if seen[spec.id] || spec.label == "" || spec.group == "" || len(spec.types) == 0 || len(spec.columns) == 0 {
			t.Errorf("list %q: duplicate or incomplete: %+v", spec.id, spec)
		}
		seen[spec.id] = true
		for _, objectType := range spec.types {
			if objectType != strings.ToLower(objectType) {
				t.Errorf("list %q: object type %q is not in lower case", spec.id, objectType)
			}
		}
		// Every list's query is valid, whatever the scan holds.
		if _, err := engine.GetSystemListContext(t.Context(), "a|scan-a|", spec.id, 0); err != nil {
			t.Errorf("list %q: %v", spec.id, err)
		}
	}
}
