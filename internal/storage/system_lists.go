package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrSystemListUnknown is returned for a list ID that names no list.
var ErrSystemListUnknown = errors.New("unknown system list")

// maxSystemListRows bounds the rows of one page of a list.
const maxSystemListRows = 5000

// The kinds of a list column, which say how a client aligns and sorts it.
const (
	SystemListText   = "text"
	SystemListTime   = "time"
	SystemListNumber = "number"

	// What the value of a list column refers to.
	SystemListLinkUser = "user"
	SystemListLinkPath = "path"
)

// systemListColumn is one column of a list. Its value is the first of paths
// that the object has, read as text, or what sql gives: an expression over
// raw (the object), entity and object_type, and for the connections list c
// (the connection).
type systemListColumn struct {
	id    string
	label string
	kind  string
	paths []string
	sql   string
	// link says what the value refers to: an account or a file path
	// (SystemListLinkUser, SystemListLinkPath). A client offers the way from
	// such a value to the other sections of the system.
	link string
}

// user and path mark a column as a reference.
func (c systemListColumn) user() systemListColumn {
	c.link = SystemListLinkUser
	return c
}

func (c systemListColumn) path() systemListColumn {
	c.link = SystemListLinkPath
	return c
}

// systemListSpec describes one list of the System view: the objects of some
// types that one scan logged, one row for each object.
type systemListSpec struct {
	id    string
	label string
	group string
	// types holds the object types in lower case.
	types   []string
	columns []systemListColumn
	// connections makes a row of every socket of a process instead of every
	// object.
	connections bool
}

func textColumn(id, label string, paths ...string) systemListColumn {
	return systemListColumn{id: id, label: label, kind: SystemListText, paths: paths}
}

func timeColumn(id, label string, paths ...string) systemListColumn {
	return systemListColumn{id: id, label: label, kind: SystemListTime, paths: paths}
}

func numberColumn(id, label string, paths ...string) systemListColumn {
	return systemListColumn{id: id, label: label, kind: SystemListNumber, paths: paths}
}

func sqlColumn(id, label, kind, expression string) systemListColumn {
	return systemListColumn{id: id, label: label, kind: kind, sql: expression}
}

// yesNoSQL writes a JSON boolean as yes or no, and nothing for an object
// without the field.
func yesNoSQL(path, yes, no string) string {
	return fmt.Sprintf(`CASE json_extract_string(raw, '%s') WHEN 'true' THEN '%s' WHEN 'false' THEN '%s' END`, path, yes, no)
}

// joinedSQL writes a JSON array of texts as one text.
func joinedSQL(path string) string {
	return fmt.Sprintf(`array_to_string(json_extract_string(raw, '%s[*]'), ', ')`, path)
}

// fileNameSQL is the last part of a path.
func fileNameSQL(path string) string {
	return fmt.Sprintf(`regexp_extract(json_extract_string(raw, '%s'), '[^/\\]+$')`, path)
}

// The groups of the lists, in the order of the System view.
const (
	systemGroupExecution   = "Execution"
	systemGroupPersistence = "Persistence"
	systemGroupNetwork     = "Network"
	systemGroupAccounts    = "Accounts"
	systemGroupUserActions = "User activity"
	systemGroupSystem      = "System"
)

// systemLists holds the lists in the order of the System view. THOR's own
// field names are the source of every column; an object type that a list
// names but a scan did not log adds nothing.
var systemLists = []systemListSpec{
	{
		id: "execution", label: "Program execution", group: systemGroupExecution,
		types: []string{"amcache entry", "shim cache entry", "process start"},
		columns: []systemListColumn{
			sqlColumn("path", "Program", SystemListText, `COALESCE(NULLIF(json_extract_string(raw, '$.file.path'), ''), NULLIF(json_extract_string(raw, '$.path'), ''), NULLIF(json_extract_string(raw, '$.process'), ''), entity)`).path(),
			sqlColumn("time", "Last seen", SystemListTime, `COALESCE(NULLIF(json_extract_string(raw, '$.first_run'), ''), NULLIF(json_extract_string(raw, '$.timestamp'), ''), json_extract_string(raw, '$.start_times[#-1]'))`),
			sqlColumn("starts", "Starts", SystemListNumber, `json_array_length(json_extract(raw, '$.start_times'))`),
			sqlColumn("executed", "Executed", SystemListText, yesNoSQL("$.exec_flag", "yes", "no")),
			textColumn("product", "Product", "$.product", "$.desc"),
			textColumn("company", "Company", "$.company"),
			textColumn("sha1", "SHA-1", "$.sha1", "$.file.hashes.sha1"),
		},
	},
	{
		id: "services", label: "Services", group: systemGroupPersistence,
		types: []string{"windows service", "systemd service"},
		columns: []systemListColumn{
			sqlColumn("name", "Service", SystemListText, `COALESCE(NULLIF(json_extract_string(raw, '$.key_name'), ''), `+fileNameSQL("$.unit.path")+`)`),
			textColumn("image", "Image or command", "$.image.path", "$.command").path(),
			textColumn("start", "Start", "$.start_type"),
			textColumn("kind", "Kind", "$.service_type"),
			textColumn("user", "Runs as", "$.user", "$.run_as_user").user(),
			timeColumn("modified", "Modified", "$.modified"),
			textColumn("display", "Display name", "$.service_name"),
			textColumn("key", "Key or unit", "$.key", "$.unit.path"),
		},
	},
	{
		id: "scheduled-tasks", label: "Scheduled tasks", group: systemGroupPersistence,
		types: []string{"scheduled task", "registry scheduled task", "cron job"},
		columns: []systemListColumn{
			sqlColumn("name", "Task", SystemListText, `COALESCE(NULLIF(json_extract_string(raw, '$.name'), ''), NULLIF(replace(json_extract_string(raw, '$.path'), chr(0), ''), ''), json_extract_string(raw, '$.schedule'))`),
			textColumn("command", "Command", "$.commands[0]", "$.command"),
			textColumn("user", "User", "$.user").user(),
			sqlColumn("enabled", "Enabled", SystemListText, yesNoSQL("$.enabled", "yes", "no")),
			timeColumn("last_run", "Last run", "$.last_run"),
			timeColumn("next_run", "Next run", "$.next_run"),
			sqlColumn("file", "Task file", SystemListText, `CASE WHEN LOWER(object_type) = 'scheduled task' THEN json_extract_string(raw, '$.path') END`).path(),
		},
	},
	{
		id: "autoruns", label: "Autoruns", group: systemGroupPersistence,
		types: []string{"autorun entry", "wmi startup command", "wmi element"},
		columns: []systemListColumn{
			textColumn("entry", "Entry", "$.entry", "$.caption", "$.event_consumer_name", "$.key"),
			textColumn("command", "Command", "$.launch_string", "$.command", "$.event_filter"),
			textColumn("image", "Image", "$.image.path").path(),
			textColumn("location", "Location", "$.location", "$.event_filter_name"),
			textColumn("kind", "Kind", "$.autorun_type", "$.filter_type"),
		},
	},
	{
		id: "connections", label: "Network connections", group: systemGroupNetwork,
		types: []string{"process"}, connections: true,
		columns: []systemListColumn{
			sqlColumn("process", "Process", SystemListText, `COALESCE(NULLIF(json_extract_string(raw, '$.name'), ''), `+fileNameSQL("$.image.path")+`)`),
			numberColumn("pid", "PID", "$.pid"),
			sqlColumn("state", "State", SystemListText, `UPPER(json_extract_string(c, '$.status'))`),
			sqlColumn("local", "Local", SystemListText, `concat_ws(':', NULLIF(json_extract_string(c, '$.ip'), ''), NULLIF(json_extract_string(c, '$.port'), '0'))`),
			// A listening socket has no peer, whatever address THOR wrote.
			sqlColumn("remote", "Remote", SystemListText, `CASE WHEN UPPER(json_extract_string(c, '$.status')) <> 'LISTEN' AND COALESCE(json_extract_string(c, '$.remote_ip'), '') NOT IN ('', '0.0.0.0', '::', '*')
			     THEN concat_ws(':', json_extract_string(c, '$.remote_ip'), NULLIF(json_extract_string(c, '$.remote_port'), '0')) END`),
			sqlColumn("protocol", "Protocol", SystemListText, `UPPER(json_extract_string(c, '$.protocol'))`),
			textColumn("user", "User", "$.owner").user(),
			textColumn("image", "Image", "$.image.path").path(),
		},
	},
	{
		id: "firewall-rules", label: "Firewall rules", group: systemGroupNetwork,
		types: []string{"firewall rule"},
		columns: []systemListColumn{
			textColumn("name", "Rule", "$.name"),
			sqlColumn("direction", "Direction", SystemListText, yesNoSQL("$.inbound", "in", "out")),
			sqlColumn("action", "Action", SystemListText, yesNoSQL("$.allow", "allow", "block")),
			sqlColumn("enabled", "Enabled", SystemListText, yesNoSQL("$.enabled", "yes", "no")),
			textColumn("protocol", "Protocol", "$.protocol"),
			sqlColumn("local_ports", "Local ports", SystemListText, joinedSQL("$.local_ports")),
			sqlColumn("remote_ports", "Remote ports", SystemListText, joinedSQL("$.remote_ports")),
			sqlColumn("remote_ips", "Remote addresses", SystemListText, joinedSQL("$.remote_ips")),
			textColumn("program", "Program", "$.path").path(),
		},
	},
	{
		id: "shares", label: "Network shares", group: systemGroupNetwork,
		types: []string{"network share"},
		columns: []systemListColumn{
			textColumn("name", "Share", "$.name"),
			textColumn("path", "Path", "$.path").path(),
		},
	},
	{
		id: "name-resolution", label: "DNS cache and hosts file", group: systemGroupNetwork,
		types: []string{"dns cache entry", "hosts file entry"},
		columns: []systemListColumn{
			textColumn("host", "Host", "$.host"),
			textColumn("ip", "Address", "$.ip"),
		},
	},
	{
		id: "users", label: "Users", group: systemGroupAccounts,
		types: []string{"windows user", "unix user"},
		columns: []systemListColumn{
			textColumn("user", "User", "$.user", "$.name").user(),
			textColumn("full_name", "Full name", "$.full_name"),
			sqlColumn("admin", "Administrator", SystemListText, yesNoSQL("$.is_admin", "yes", "no")),
			sqlColumn("active", "Active", SystemListText, yesNoSQL("$.active", "yes", "no")),
			timeColumn("last_logon", "Last logon", "$.last_logon"),
			numberColumn("logons", "Logons", "$.num_logons"),
			numberColumn("uid", "UID", "$.uid"),
			textColumn("home", "Home", "$.home").path(),
			textColumn("shell", "Shell", "$.shell"),
			textColumn("comment", "Comment", "$.comment"),
		},
	},
	{
		id: "sessions", label: "Logon sessions and profiles", group: systemGroupAccounts,
		types: []string{"lsa session", "logged in user", "user profile"},
		columns: []systemListColumn{
			textColumn("user", "User", "$.user").user(),
			textColumn("session", "Session", "$.session_type"),
			timeColumn("logon", "Logon or profile created", "$.logon_time", "$.created"),
			timeColumn("modified", "Profile modified", "$.modified"),
			textColumn("auth", "Authentication", "$.auth_package"),
			textColumn("server", "Server", "$.server"),
		},
	},
	{
		id: "ssh-keys", label: "SSH authorized keys", group: systemGroupAccounts,
		types: []string{"authorized_keys entry"},
		columns: []systemListColumn{
			textColumn("comment", "Comment", "$.comment"),
			textColumn("key_type", "Key type", "$.key_type"),
			textColumn("key", "Key", "$.key"),
		},
	},
	{
		id: "browser", label: "Browser history and downloads", group: systemGroupUserActions,
		types: []string{"web page visit", "web download"},
		columns: []systemListColumn{
			textColumn("url", "URL", "$.url"),
			timeColumn("time", "Time", "$.time"),
			textColumn("title", "Page title", "$.title"),
			textColumn("file", "Downloaded to", "$.file.path").path(),
		},
	},
	{
		id: "recent", label: "Recent files and folders", group: systemGroupUserActions,
		types: []string{"jump list entry", "shellbag entry"},
		columns: []systemListColumn{
			// A shellbag names its folder after the shell's own prefix, with a
			// doubled backslash behind the drive.
			sqlColumn("path", "Path", SystemListText, `CASE WHEN LOWER(object_type) = 'shellbag entry'
			     THEN COALESCE(NULLIF(replace(regexp_extract(json_extract_string(raw, '$.path'), '[A-Za-z]:\\.*'), '\\', '\'), ''),
			                   NULLIF(json_extract_string(raw, '$.path'), ''), json_extract_string(raw, '$.name'))
			     ELSE json_extract_string(raw, '$.path') END`).path(),
			timeColumn("accessed", "Last access", "$.last_access", "$.date_access"),
			numberColumn("count", "Accesses", "$.access_count"),
			sqlColumn("pinned", "Pinned", SystemListText, yesNoSQL("$.pinned", "yes", "no")),
		},
	},
	{
		id: "kernel", label: "Kernel modules and eBPF programs", group: systemGroupSystem,
		types: []string{"linux kernel module", "ebpf program"},
		columns: []systemListColumn{
			textColumn("name", "Name", "$.name"),
			textColumn("state", "State or program type", "$.load_state", "$.program_type"),
			textColumn("file", "File or attach target", "$.file.path", "$.attach_target").path(),
			numberColumn("size", "Size", "$.size"),
			timeColumn("loaded", "Loaded", "$.load_time"),
			textColumn("version", "Version or tag", "$.version", "$.tag"),
		},
	},
	{
		id: "named-objects", label: "Mutexes, pipes and events", group: systemGroupSystem,
		types: []string{"mutex", "named pipe", "event"},
		columns: []systemListColumn{
			textColumn("name", "Name", "$.mutex", "$.pipe", "$.event"),
		},
	},
	{
		id: "antivirus-exclusions", label: "Antivirus exclusions", group: systemGroupSystem,
		types: []string{"antivirus exclusion"},
		columns: []systemListColumn{
			textColumn("exclusion", "Exclusion", "$.exclusion"),
			textColumn("kind", "Kind", "$.exclusion_type"),
		},
	},
	{
		id: "environment", label: "Environment variables", group: systemGroupSystem,
		types: []string{"environment variable"},
		columns: []systemListColumn{
			textColumn("variable", "Variable", "$.variable"),
			textColumn("value", "Value", "$.value"),
		},
	},
}

func systemListByID(id string) (systemListSpec, bool) {
	for _, list := range systemLists {
		if list.id == id {
			return list, true
		}
	}
	return systemListSpec{}, false
}

// valueSQL is the expression of a column's value.
func (c systemListColumn) valueSQL() string {
	if c.sql != "" {
		return c.sql
	}
	parts := make([]string, 0, len(c.paths))
	for _, path := range c.paths {
		parts = append(parts, fmt.Sprintf("NULLIF(json_extract_string(raw, '%s'), '')", path))
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return "COALESCE(" + strings.Join(parts, ", ") + ")"
}

func quotedSQLList(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, value := range values {
		quoted = append(quoted, "'"+strings.ReplaceAll(value, "'", "''")+"'")
	}
	return strings.Join(quoted, ", ")
}

// SystemSection is one list a scan has objects for.
type SystemSection struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Group string `json:"group"`
	// Count is the number of objects; nil for the connections, which are
	// counted when the list is read.
	Count *int `json:"count,omitempty"`
}

// ListSystemSectionsContext returns the lists that the scan scanKey has
// objects for, in the order of the System view. Neither the saved exclusion
// filters nor the configured date window apply.
func (e *DuckDBEngine) ListSystemSectionsContext(ctx context.Context, scanKey string) ([]SystemSection, error) {
	hostname, scanID, sourceFile := parseProcessScanKey(scanKey)
	rows, err := e.db.QueryContext(ctx, `
		WITH rows AS NOT MATERIALIZED (
			SELECT object_id, LOWER(TRIM(object_type)) AS object_type,
			       `+systemTreeIdentitySQL+`
			FROM events
		)
		SELECT object_type, COUNT(DISTINCT object_id)
		FROM rows
		WHERE 1=1`+sameSourceScopeSQL(1, 2, 3)+`
		GROUP BY object_type`, hostname, scanID, sourceFile)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var objectType string
		var count int
		if err := rows.Scan(&objectType, &count); err != nil {
			return nil, err
		}
		counts[objectType] = count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	sections := make([]SystemSection, 0, len(systemLists))
	for _, list := range systemLists {
		total := 0
		for _, objectType := range list.types {
			total += counts[objectType]
		}
		if total == 0 {
			continue
		}
		section := SystemSection{ID: list.id, Label: list.label, Group: list.group}
		if !list.connections {
			count := total
			section.Count = &count
		}
		sections = append(sections, section)
	}
	return sections, nil
}

// SystemListColumn names a column of a list.
type SystemListColumn struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Kind is text, time or number.
	Kind string `json:"kind"`
	// Link is user or path for a column whose value is an account or a file
	// path, which lead to the other sections of the system.
	Link string `json:"link,omitempty"`
}

// SystemListRow is one object of a list. Cells holds the values of the
// list's columns as text, nil for a value the object does not have.
type SystemListRow struct {
	EventID    string    `json:"event_id"`
	Score      float64   `json:"score"`
	ObjectType string    `json:"object_type"`
	Cells      []*string `json:"cells"`
}

// SystemList is one page of a list of a scan: its rows with the highest
// score first.
type SystemList struct {
	ID      string
	Label   string
	Columns []SystemListColumn
	Rows    []SystemListRow
	// Total counts the rows of the whole list.
	Total int
}

// GetSystemListContext returns the list listID of the scan scanKey: one row
// for each object THOR logged, of the event with its highest score, or for
// the connections one row for each socket of a process. Neither the saved
// exclusion filters nor the configured date window apply.
//
// A list comes in pages of maxSystemListRows rows; offset is the number of
// rows before the page. The order is the same for every page of one query
// generation.
func (e *DuckDBEngine) GetSystemListContext(ctx context.Context, scanKey, listID string, offset int) (*SystemList, error) {
	spec, ok := systemListByID(listID)
	if !ok {
		return nil, ErrSystemListUnknown
	}
	if offset < 0 {
		offset = 0
	}
	hostname, scanID, sourceFile := parseProcessScanKey(scanKey)

	values := make([]string, 0, len(spec.columns))
	for index, column := range spec.columns {
		values = append(values, fmt.Sprintf("CAST((%s) AS VARCHAR) AS c%d", column.valueSQL(), index))
	}
	// One row for each object, of the event with its highest score; a
	// process has a row for each of its timestamps, and its start is the
	// event of its sockets.
	objects := `
		objects AS (
			SELECT arg_max(event_id, score * 2 + CASE WHEN UPPER(time_kind) = 'CREATED' THEN 1 ELSE 0 END) AS event_id,
			       COALESCE(MAX(score), 0) AS score, any_value(raw) AS raw, any_value(entity) AS entity,
			       any_value(object_type) AS object_type
			FROM rows
			WHERE 1=1` + sameSourceScopeSQL(1, 2, 3) + `
			GROUP BY object_id
		)`
	from, tieBreak := "objects", ""
	if spec.connections {
		// The sockets of one process by state and local address.
		tieBreak = ", c2, c3"
		objects += `,
		sockets AS (
			SELECT event_id, score, raw, entity, object_type, unnest(json_extract(raw, '$.connections[*]')) AS c
			FROM objects
		)`
		from = "sockets"
	}
	query := `
		WITH rows AS NOT MATERIALIZED (
			SELECT object_id, event_id, score, time_kind, COALESCE(raw_object, '') AS raw, COALESCE(entity, '') AS entity,
			       TRIM(object_type) AS object_type,
			       ` + systemTreeIdentitySQL + `
			FROM events
			WHERE LOWER(TRIM(object_type)) IN (` + quotedSQLList(spec.types) + `)
		),` + objects + `
		SELECT event_id, score, object_type, ` + strings.Join(values, ", ") + `, COUNT(*) OVER ()
		FROM ` + from + `
		ORDER BY score DESC, c0, event_id` + tieBreak + `
		LIMIT ` + strconv.Itoa(maxSystemListRows) + ` OFFSET ` + strconv.Itoa(offset)
	rows, err := e.db.QueryContext(ctx, query, hostname, scanID, sourceFile)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := &SystemList{ID: spec.id, Label: spec.label, Rows: make([]SystemListRow, 0)}
	for _, column := range spec.columns {
		list.Columns = append(list.Columns, SystemListColumn{ID: column.id, Label: column.label, Kind: column.kind, Link: column.link})
	}
	for rows.Next() {
		row := SystemListRow{Cells: make([]*string, len(spec.columns))}
		cells := make([]sql.NullString, len(spec.columns))
		targets := []interface{}{&row.EventID, &row.Score, &row.ObjectType}
		for index := range cells {
			targets = append(targets, &cells[index])
		}
		targets = append(targets, &list.Total)
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		for index, cell := range cells {
			if cell.Valid && cell.String != "" {
				value := cell.String
				row.Cells[index] = &value
			}
		}
		list.Rows = append(list.Rows, row)
	}
	return list, rows.Err()
}
