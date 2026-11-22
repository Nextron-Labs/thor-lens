package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// ErrSystemTreeKind is returned for a tree kind other than files or registry.
var ErrSystemTreeKind = errors.New("unknown system tree kind")

const (
	// SystemTreeFiles is the tree of the file paths a scan logged.
	SystemTreeFiles = "files"
	// SystemTreeRegistry is the tree of the registry keys a scan logged.
	SystemTreeRegistry = "registry"
	// SystemTreeProcesses names the process tree in an event's location.
	SystemTreeProcesses = "processes"

	// maxSystems bounds the systems ListSystemsContext returns.
	maxSystems = 5000
	// maxSystemTreeNodes bounds the nodes of one level, and of one search.
	maxSystemTreeNodes = 2000
	maxSystemTreeFound = 500
)

// SystemScan is one scan of one system: the unit whose processes, files and
// registry keys the System view shows as trees.
type SystemScan struct {
	// Key names the scan among those of the case; a process tree carries the
	// key of its scan.
	Key      string `json:"key"`
	Hostname string `json:"hostname,omitempty"`
	ScanID   string `json:"scan_id,omitempty"`
	// SourceFile is set when host and scan ID do not identify the scan.
	SourceFile string  `json:"source_file,omitempty"`
	Rows       int64   `json:"rows"`
	MaxScore   float64 `json:"max_score"`
	// ProcessCount counts the processes THOR logged, and ProcessEventID names
	// the process event with the highest score, which opens the scan's
	// process tree. It is empty for a scan without process objects.
	ProcessCount   int    `json:"process_count"`
	ProcessEventID string `json:"process_event_id,omitempty"`
}

// ListSystemsContext returns the scans of the case, the scan with the highest
// score first. The saved exclusion filters and the configured date window do
// not apply, as for the trees.
//
// A scan is told apart by host and scan ID, across imported files, and by its
// source file when one of the two is missing, as sameSourceScopeSQL does.
// Rows of a file that lack an identity while the file's other rows have one,
// such as a line THOR wrote before it knew its scan ID, are no scan of their
// own.
func (e *DuckDBEngine) ListSystemsContext(ctx context.Context) ([]SystemScan, bool, error) {
	query := `
		WITH rows AS (
			SELECT event_id, object_id, time_kind, score,
			       LOWER(TRIM(object_type)) = 'process' AS is_process,
			       ` + scanIdentityHostnameSQL + ` AS source_hostname,
			       ` + scanIdentityScanIDSQL + ` AS source_scan_id,
			       COALESCE(source_file, '') AS source_provenance,
			       TRIM(COALESCE(hostname, '')) AS hostname
			FROM events
		)
		SELECT COALESCE(MIN(hostname) FILTER (WHERE hostname <> ''), ''),
		       source_scan_id, source_provenance,
		       COUNT(*), COALESCE(MAX(score), 0),
		       COUNT(DISTINCT object_id) FILTER (WHERE is_process),
		       COALESCE(arg_max(event_id, score * 2 + CASE WHEN UPPER(time_kind) = 'CREATED' THEN 1 ELSE 0 END) FILTER (WHERE is_process), ''),
		       COALESCE(MAX(score) FILTER (WHERE is_process), 0)
		FROM rows
		GROUP BY source_hostname, source_scan_id, source_provenance
		ORDER BY source_hostname, source_scan_id, source_provenance
		LIMIT ` + strconv.Itoa(maxSystems*4+1)
	rows, err := e.db.QueryContext(ctx, query)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	type group struct {
		scan         SystemScan
		file         string
		processScore float64
	}
	var groups []group
	truncated := false
	for rows.Next() {
		if len(groups) == maxSystems*4 {
			truncated = true
			break
		}
		var g group
		if err := rows.Scan(&g.scan.Hostname, &g.scan.ScanID, &g.file, &g.scan.Rows, &g.scan.MaxScore,
			&g.scan.ProcessCount, &g.scan.ProcessEventID, &g.processScore); err != nil {
			return nil, false, err
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}

	// The files whose rows carry a complete identity.
	identified := make(map[string]bool)
	for _, g := range groups {
		if g.scan.Hostname != "" && g.scan.ScanID != "" {
			identified[g.file] = true
		}
	}
	merged := make(map[string]*group)
	var order []string
	for _, g := range groups {
		complete := g.scan.Hostname != "" && g.scan.ScanID != ""
		if !complete && g.file != "" && identified[g.file] {
			continue
		}
		if !complete {
			g.scan.SourceFile = g.file
		}
		g.scan.Key = processScanKey(g.scan.Hostname, g.scan.ScanID, g.file)
		current, seen := merged[g.scan.Key]
		if !seen {
			copied := g
			merged[g.scan.Key] = &copied
			order = append(order, g.scan.Key)
			continue
		}
		// One scan in several imported files.
		current.scan.Rows += g.scan.Rows
		current.scan.ProcessCount += g.scan.ProcessCount
		if g.scan.MaxScore > current.scan.MaxScore {
			current.scan.MaxScore = g.scan.MaxScore
		}
		if g.scan.ProcessEventID != "" && (current.scan.ProcessEventID == "" || g.processScore > current.processScore) {
			current.scan.ProcessEventID = g.scan.ProcessEventID
			current.processScore = g.processScore
		}
	}

	systems := make([]SystemScan, 0, len(order))
	for _, key := range order {
		systems = append(systems, merged[key].scan)
	}
	sort.SliceStable(systems, func(i, j int) bool {
		if systems[i].MaxScore != systems[j].MaxScore {
			return systems[i].MaxScore > systems[j].MaxScore
		}
		return systems[i].Key < systems[j].Key
	})
	if len(systems) > maxSystems {
		systems, truncated = systems[:maxSystems], true
	}
	return systems, truncated, nil
}

// parseProcessScanKey splits a scan key into the lower-cased host name, the
// scan ID and the source file of processScanKey.
func parseProcessScanKey(key string) (hostname, scanID, sourceFile string) {
	parts := strings.SplitN(key, "|", 3)
	for len(parts) < 3 {
		parts = append(parts, "")
	}
	return parts[0], parts[1], parts[2]
}

// SystemTreeNode is one entry of a level of a file or registry tree: a
// folder, a file, a key or a value, as far as the log names it. An entry can
// be both an object of its own and the parent of others.
type SystemTreeNode struct {
	// Name is the entry's own name; in a search result, its whole path.
	Name string `json:"name"`
	// Path names the entry in a request for its children. It is compared as
	// the system compares paths, so a Windows path is in lower case.
	Path string `json:"path"`
	// DisplayPath is the whole path as the log writes it.
	DisplayPath string `json:"display_path"`
	// Descendants counts the paths below the entry that the scan logged.
	Descendants int `json:"descendants"`
	// Objects counts the objects THOR logged for the entry itself, Types
	// names their object types, Score is their highest score, and EventID
	// the event of the one with the highest score.
	Objects int      `json:"objects"`
	Types   []string `json:"types,omitempty"`
	Score   float64  `json:"score"`
	EventID string   `json:"event_id,omitempty"`
	// MaxScore is the highest score of the entry and everything below it.
	MaxScore float64 `json:"max_score"`
	// Owner is the owner THOR recorded for the file or folder itself.
	Owner string `json:"owner,omitempty"`
	// Referenced marks a path of a file tree that other objects name while
	// the log has neither a file nor an MFT entry for it: the file may be
	// gone, or THOR did not examine its folder.
	Referenced bool `json:"referenced,omitempty"`
}

// SystemTreeLevel holds a page of the entries below one path, folders and
// keys with entries of their own first, or of the paths a search found, the
// highest score first.
type SystemTreeLevel struct {
	Nodes []SystemTreeNode
	// Total counts the entries of the whole level or search.
	Total int
}

// SystemTreeQuery selects a level of a tree or searches it.
type SystemTreeQuery struct {
	Kind    string
	ScanKey string
	// Path is the entry whose children are asked for; empty for the roots.
	Path string
	// Search finds the paths that contain it, whatever their level; Path is
	// then ignored.
	Search string
	// MinScore keeps the entries that have this score or a higher one, at or
	// below them; zero keeps every entry.
	MinScore int
	// ReferencedOnly keeps the entries of a file tree that are referenced
	// only (SystemTreeNode.Referenced), at or below them.
	ReferencedOnly bool
	// Owner keeps the files and folders of a file tree that this user owns,
	// and the folders that lead to them. It is compared without the domain
	// or computer THOR writes before a Windows account, whatever the case.
	Owner string
	// Offset is the number of entries before the page: a level comes in
	// pages of maxSystemTreeNodes entries, a search in pages of
	// maxSystemTreeFound paths, in the same order for one query generation.
	Offset int
}

// systemTreeSource describes where the paths of a tree kind come from.
type systemTreeSource struct {
	separator string
	// pathsSQL selects display_path, object_id, object_type, score, event_id
	// and owner of the rows that carry a path, with the scan identity columns
	// of sameSourceScopeSQL. rowFilter is a condition on every stored row,
	// and entityFilter one on the rows whose path is their entity: DuckDB
	// applies both before it reads the other columns.
	pathsSQL func(rowFilter, entityFilter string) string
	// normSQL compares display_path as the system does.
	normSQL string
	// prioritySQL prefers the object types that are the entry itself over
	// those that only name it. In a file tree zero marks the types that only
	// name a path.
	prioritySQL string
}

var systemTreeIdentitySQL = scanIdentityHostnameSQL + ` AS source_hostname,
			       ` + scanIdentityScanIDSQL + ` AS source_scan_id,
			       COALESCE(source_file, '') AS source_provenance`

// systemTreeExtraTable holds the file paths that object types carry inside
// their object, not as their entity: a process and an autorun entry their
// image, a firewall rule its program, a network share and a shellbag their
// folder, a PowerShell module its file, and on Linux a kernel module its
// file, a systemd service its unit and a user the home directory. Reading
// them means reading the objects of the whole case, so the engine does it
// once per query generation (ensureSystemTreeExtra).
const systemTreeExtraTable = "lens_system_tree_extra"

var systemTreeExtraSQL = `
	SELECT path, object_id, object_type, score, event_id, source_hostname, source_scan_id, source_provenance
	FROM (
		SELECT CASE LOWER(TRIM(object_type))
		           WHEN 'process' THEN json_extract_string(raw_object, '$.image.path')
		           WHEN 'autorun entry' THEN json_extract_string(raw_object, '$.image.path')
		           WHEN 'linux kernel module' THEN json_extract_string(raw_object, '$.file.path')
		           WHEN 'systemd service' THEN json_extract_string(raw_object, '$.unit.path')
		           WHEN 'unix user' THEN json_extract_string(raw_object, '$.home')
		           -- A shellbag names its folder after the shell's own prefix,
		           -- with a doubled backslash behind the drive.
		           WHEN 'shellbag entry' THEN replace(regexp_extract(json_extract_string(raw_object, '$.path'), '[A-Za-z]:\\.*'), '\\', '\')
		           ELSE json_extract_string(raw_object, '$.path')
		       END AS path,
		       object_id, TRIM(object_type) AS object_type, score, event_id,
		       ` + systemTreeIdentitySQL + `
		FROM events
		WHERE LOWER(TRIM(object_type)) IN ('process', 'autorun entry', 'firewall rule', 'network share', 'shellbag entry',
		                                   'powershell module analysis cache module entry', 'linux kernel module',
		                                   'systemd service', 'unix user')
	)
	WHERE path LIKE '/%' OR regexp_matches(path, '^[A-Za-z]:(\\|$)')`

// systemTreeExtraCache says for which query generation systemTreeExtraTable
// was built; zero means not yet.
type systemTreeExtraCache struct {
	mu         sync.Mutex
	generation uint64
}

// ensureSystemTreeExtra builds systemTreeExtraTable for the current query
// generation, once: concurrent callers wait for one build. A static case
// never changes and every live publication advances the generation. The
// in-memory database is shared by the engine's connections, and a reader of
// the table that is replaced keeps the version it started with.
func (e *DuckDBEngine) ensureSystemTreeExtra(ctx context.Context) error {
	generation := e.CurrentQueryGeneration()
	cache := &e.systemTreeExtra
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.generation == generation {
		return nil
	}
	if _, err := e.db.ExecContext(ctx, "CREATE OR REPLACE TABLE "+systemTreeExtraTable+" AS "+systemTreeExtraSQL); err != nil {
		return err
	}
	cache.generation = generation
	return nil
}

// filePathsSQL selects the file paths a scan logged. For most object types
// the path is the entity: a file, an MFT entry, what the AmCache, the shim
// cache, a jump list or a download names, a process start, the image of a
// service, the file of a scheduled task, an antivirus exclusion. The others
// are in systemTreeExtraTable.
//
// An event log entry is no source: THOR logs the entries with findings, and
// an event log on a disk can be that of another computer.
func filePathsSQL(rowFilter, entityFilter string) string {
	return `
			SELECT rtrim(CASE WHEN path LIKE '/%' THEN path ELSE replace(path, '\', '/') END, '/') AS display_path,
			       object_id, object_type, score, event_id, owner, source_hostname, source_scan_id, source_provenance
			FROM (
				SELECT entity AS path, object_id, TRIM(object_type) AS object_type, score, event_id,
				       CASE WHEN LOWER(TRIM(object_type)) = 'file' THEN json_extract_string(raw_object, '$.permissions.owner') END AS owner,
				       ` + systemTreeIdentitySQL + `
				FROM events
				WHERE LOWER(TRIM(object_type)) IN ('file', 'mft entry', 'amcache entry', 'shim cache entry', 'process start',
				                                   'windows service', 'scheduled task', 'jump list entry', 'web download',
				                                   'antivirus exclusion')
				  AND ` + entityFilter + ` AND ` + rowFilter + `
				UNION ALL
				SELECT path, object_id, object_type, score, event_id, NULL AS owner, source_hostname, source_scan_id, source_provenance
				FROM ` + systemTreeExtraTable + `
				WHERE ` + rowFilter + `
			)
			WHERE path LIKE '/%' OR regexp_matches(path, '^[A-Za-z]:(\\|$)')`
}

// registryPathsSQL selects the registry keys a scan logged. THOR writes a
// value's key with the value's name as its last part.
func registryPathsSQL(rowFilter, _ string) string {
	return `
			SELECT trim(COALESCE(json_extract_string(raw_object, '$.key'), ''), '\') AS display_path,
			       object_id, TRIM(object_type) AS object_type, score, event_id, NULL AS owner,
			       ` + systemTreeIdentitySQL + `
			FROM events
			WHERE LOWER(TRIM(object_type)) IN ('registry key', 'registry value', 'windows service')
			  AND ` + rowFilter
}

var systemTreeSources = map[string]systemTreeSource{
	SystemTreeFiles: {
		separator:   "/",
		pathsSQL:    filePathsSQL,
		normSQL:     `CASE WHEN display_path LIKE '/%' OR display_path = '' THEN display_path ELSE LOWER(display_path) END`,
		prioritySQL: `CASE LOWER(object_type) WHEN 'file' THEN 2 WHEN 'mft entry' THEN 1 ELSE 0 END`,
	},
	SystemTreeRegistry: {
		separator:   `\`,
		pathsSQL:    registryPathsSQL,
		normSQL:     `LOWER(display_path)`,
		prioritySQL: `CASE LOWER(object_type) WHEN 'registry key' THEN 2 WHEN 'registry value' THEN 2 ELSE 1 END`,
	},
}

// accountName is an account without the domain or computer that THOR writes
// before a Windows account, in lower case: HOST\user and user are one.
func accountName(account string) string {
	account = strings.TrimSpace(account)
	if index := strings.LastIndex(account, `\`); index >= 0 {
		account = account[index+1:]
	}
	return strings.ToLower(account)
}

// accountNameSQL is accountName for the text of expression.
func accountNameSQL(expression string) string {
	return `LOWER(regexp_extract(COALESCE(` + expression + `, ''), '[^\\]*$'))`
}

var windowsDrivePath = regexp.MustCompile(`^[A-Za-z]:(/|$)`)

// GetSystemTreeLevelContext returns one level of the file or registry tree of
// a scan, or the paths of that tree a search finds. The tree holds what the
// scan logged and nothing else: the system itself can hold more. Neither the
// saved exclusion filters nor the configured date window apply.
func (e *DuckDBEngine) GetSystemTreeLevelContext(ctx context.Context, q SystemTreeQuery) (*SystemTreeLevel, error) {
	source, ok := systemTreeSources[q.Kind]
	if !ok {
		return nil, ErrSystemTreeKind
	}
	files := q.Kind == SystemTreeFiles
	referencedOnly := q.ReferencedOnly && files
	offset := max(q.Offset, 0)
	if files {
		if err := e.ensureSystemTreeExtra(ctx); err != nil {
			return nil, err
		}
	}
	hostname, scanID, sourceFile := parseProcessScanKey(q.ScanKey)
	search := strings.TrimSpace(q.Search)
	if files {
		// A file tree's paths are compared with forward slashes, whichever
		// separator the search text has.
		search = strings.ReplaceAll(search, `\`, "/")
	}
	prefix := q.Path
	if prefix != "" && !strings.HasSuffix(prefix, source.separator) {
		prefix += source.separator
	}
	// $4 is what the paths are compared with: the search text, or the path
	// whose children are asked for.
	args := []interface{}{hostname, scanID, sourceFile, prefix}
	if search != "" {
		args[3] = search
	}
	// The stored entity narrows the rows of a file tree before any path is
	// normalized: DuckDB then reads the other columns of those rows only.
	entityFilter := "TRUE"
	if files {
		switch {
		case search != "":
			// The stored entity of a Windows path has backslashes.
			entityFilter = "(contains(LOWER(entity), LOWER($4)) OR contains(LOWER(entity), LOWER($5)))"
			args = append(args, strings.ReplaceAll(search, "/", `\`))
		case windowsDrivePath.MatchString(prefix):
			entityFilter = "starts_with(LOWER(entity), $5)"
			args = append(args, strings.ReplaceAll(prefix, "/", `\`))
		case prefix != "" && prefix != "/":
			entityFilter = "starts_with(entity, $4)"
		}
	}
	// Only a file tree has an entry with an empty path: the root of a Unix
	// file system. Only there can a path be referenced without being logged
	// as an object of its own.
	notEmpty, referencedSQL, ownReferencedSQL := " AND display_path <> ''", "FALSE", "FALSE"
	if files {
		notEmpty, referencedSQL = "", "MAX(priority) = 0"
		ownReferencedSQL = "COALESCE(MAX(priority) FILTER (WHERE NOT below) = 0, FALSE)"
	}
	// The owner filter keeps the file objects of one account.
	ownerFilter := ""
	if owner := accountName(q.Owner); owner != "" && files {
		args = append(args, owner)
		ownerFilter = fmt.Sprintf(" AND "+accountNameSQL("owner")+" = $%d", len(args))
	}
	base := `
		WITH paths AS NOT MATERIALIZED (` + source.pathsSQL("TRUE", entityFilter) + `),
		scoped AS NOT MATERIALIZED (
			SELECT display_path, ` + source.normSQL + ` AS norm, object_id, object_type, score, event_id, owner,
			       ` + source.prioritySQL + ` AS priority
			FROM paths
			WHERE display_path IS NOT NULL` + notEmpty + ownerFilter + sameSourceScopeSQL(1, 2, 3) + `
		)`

	var rows *sql.Rows
	var err error
	if search != "" {
		var having []string
		if q.MinScore > 0 {
			having = append(having, "MAX(score) >= "+strconv.Itoa(q.MinScore))
		}
		if referencedOnly {
			having = append(having, "MAX(priority) = 0")
		}
		havingSQL := ""
		if len(having) > 0 {
			havingSQL = "HAVING " + strings.Join(having, " AND ")
		}
		rows, err = e.db.QueryContext(ctx, base+`,
			found AS (
				SELECT norm AS path, arg_max(display_path, priority) AS display_path, '' AS name, 0 AS descendants,
				       COUNT(DISTINCT object_id) AS objects,
				       string_agg(DISTINCT object_type, '|') AS types,
				       COALESCE(MAX(score), 0) AS score,
				       arg_max(event_id, score * 4 + priority) AS event_id,
				       COALESCE(MAX(score), 0) AS max_score,
				       `+referencedSQL+` AS referenced,
				       COALESCE(MAX(owner), '') AS owner
				FROM scoped
				WHERE norm <> '' AND contains(LOWER(norm), LOWER($4))
				GROUP BY norm `+havingSQL+`
			)
			SELECT path, display_path, name, descendants, objects, types, score, event_id, max_score, referenced, owner, COUNT(*) OVER ()
			FROM found
			ORDER BY score DESC, path
			LIMIT `+strconv.Itoa(maxSystemTreeFound)+` OFFSET `+strconv.Itoa(offset), args...)
	} else {
		var where []string
		if q.MinScore > 0 {
			where = append(where, "max_score >= "+strconv.Itoa(q.MinScore))
		}
		// Whether a path is referenced only is a property of all its objects,
		// so the level is told for every row what its path is.
		pathPriority := "0"
		if referencedOnly {
			pathPriority = "MAX(priority) OVER (PARTITION BY norm)"
			where = append(where, "holds_referenced")
		}
		whereSQL := ""
		if len(where) > 0 {
			whereSQL = "WHERE " + strings.Join(where, " AND ")
		}
		separator := "'" + source.separator + "'"
		// The casing of an entry is that of the object that is the entry
		// itself, where the log has one.
		rows, err = e.db.QueryContext(ctx, base+fmt.Sprintf(`,
			level AS NOT MATERIALIZED (
				SELECT split_part(substr(norm, length($4) + 1), %[1]s, 1) AS segment,
				       contains(substr(norm, length($4) + 1), %[1]s) AS below,
				       %[4]s AS path_priority,
				       norm, display_path, object_id, object_type, score, event_id, priority, owner
				FROM scoped
				WHERE starts_with(norm, $4) AND (norm <> '' OR $4 = '')
			),
			entries AS (
				SELECT segment,
				       arg_max(substr(display_path, 1, length($4) + length(segment)), priority) AS display_path,
				       COUNT(DISTINCT norm) FILTER (WHERE below) AS descendants,
				       COUNT(DISTINCT object_id) FILTER (WHERE NOT below) AS objects,
				       COALESCE(string_agg(DISTINCT object_type, '|') FILTER (WHERE NOT below), '') AS types,
				       COALESCE(MAX(score) FILTER (WHERE NOT below), 0) AS score,
				       COALESCE(arg_max(event_id, score * 4 + priority) FILTER (WHERE NOT below), '') AS event_id,
				       COALESCE(MAX(score), 0) AS max_score,
				       %[5]s AS referenced,
				       COALESCE(MAX(owner) FILTER (WHERE NOT below), '') AS owner,
				       bool_or(path_priority = 0) AS holds_referenced
				FROM level
				GROUP BY 1
			)
			SELECT $4 || segment, display_path, segment, descendants, objects, types, score, event_id, max_score, referenced, owner, COUNT(*) OVER ()
			FROM entries %[2]s
			ORDER BY descendants > 0 DESC, segment
			LIMIT %[3]d OFFSET %[6]d`, separator, whereSQL, maxSystemTreeNodes, pathPriority, ownReferencedSQL, offset), args...)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	level := &SystemTreeLevel{Nodes: make([]SystemTreeNode, 0)}
	for rows.Next() {
		var node SystemTreeNode
		var types string
		if err := rows.Scan(&node.Path, &node.DisplayPath, &node.Name, &node.Descendants, &node.Objects, &types,
			&node.Score, &node.EventID, &node.MaxScore, &node.Referenced, &node.Owner, &level.Total); err != nil {
			return nil, err
		}
		if types != "" {
			node.Types = strings.Split(types, "|")
			sort.Strings(node.Types)
		}
		if files {
			node.Path, node.DisplayPath = filePathNode(node.Path, node.DisplayPath)
		}
		if node.Name == "" {
			node.Name = node.DisplayPath
		} else if separator := displaySeparator(q.Kind, node.DisplayPath); strings.Contains(node.DisplayPath, separator) {
			// The name in the casing of the object that is the entry itself.
			node.Name = node.DisplayPath[strings.LastIndex(node.DisplayPath, separator)+len(separator):]
		} else {
			node.Name = node.DisplayPath
		}
		level.Nodes = append(level.Nodes, node)
	}
	return level, rows.Err()
}

// filePathNode gives the root of a Unix file system a path and a name, and
// writes a Windows path with the backslashes of the log.
func filePathNode(path, displayPath string) (string, string) {
	if path == "" {
		return "/", "/"
	}
	if windowsDrivePath.MatchString(displayPath) {
		displayPath = strings.ReplaceAll(displayPath, "/", `\`)
	}
	return path, displayPath
}

// displaySeparator is the separator of a display path.
func displaySeparator(kind, displayPath string) string {
	if kind == SystemTreeRegistry || !strings.HasPrefix(displayPath, "/") {
		return `\`
	}
	return "/"
}

// SystemLocation is the place of an event in the trees of its scan.
type SystemLocation struct {
	// ScanKey names the event's scan as SystemScan.Key does.
	ScanKey string `json:"system"`
	// Kind is processes, files or registry; empty for an event that has no
	// place in a tree. Path is the SystemTreeNode.Path of a file or key.
	Kind        string `json:"kind,omitempty"`
	Path        string `json:"path,omitempty"`
	DisplayPath string `json:"display_path,omitempty"`
}

// GetSystemLocationContext returns where the event eventID is in the trees
// of its scan. A process is in the process tree; with preferFiles its place
// is that of its image in the file tree, where the log names one.
func (e *DuckDBEngine) GetSystemLocationContext(ctx context.Context, eventID string, preferFiles bool) (*SystemLocation, error) {
	event, err := e.GetEventDetailContext(ctx, eventID)
	if err != nil {
		return nil, err
	}
	location := &SystemLocation{ScanKey: processScanKey(event.Hostname, event.ScanID, event.SourceFile)}
	process := isProcessObjectType(event.ObjectType)
	if process && !preferFiles {
		location.Kind = SystemTreeProcesses
		return location, nil
	}
	if err := e.ensureSystemTreeExtra(ctx); err != nil {
		return nil, err
	}
	for _, kind := range []string{SystemTreeFiles, SystemTreeRegistry} {
		source := systemTreeSources[kind]
		var displayPath, norm string
		err := e.db.QueryRowContext(ctx, `
			WITH paths AS (`+source.pathsSQL("event_id = $1", "TRUE")+`)
			SELECT display_path, `+source.normSQL+`
			FROM paths WHERE display_path IS NOT NULL LIMIT 1`, eventID).Scan(&displayPath, &norm)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if kind == SystemTreeRegistry && norm == "" {
			continue
		}
		location.Kind, location.Path, location.DisplayPath = kind, norm, displayPath
		if kind == SystemTreeFiles {
			location.Path, location.DisplayPath = filePathNode(norm, displayPath)
		}
		return location, nil
	}
	if process {
		location.Kind = SystemTreeProcesses
	}
	return location, nil
}
