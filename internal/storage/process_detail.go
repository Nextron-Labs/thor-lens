package storage

import (
	"context"
	"strconv"
	"strings"
)

// maxProcessScans bounds the scans ListProcessScansContext returns.
const maxProcessScans = 5000

// maxProcessDetailItems bounds each list of a process's details. A browser
// holds thousands of handles; the count says how many there are.
const maxProcessDetailItems = 500

// ProcessScan is a scan that logged processes. EventID names one of its
// process events, the one with the highest score: it opens the scan's
// process tree.
type ProcessScan struct {
	// Key names the scan among those of the case; a process tree carries the
	// key of its scan.
	Key      string `json:"key"`
	Hostname string `json:"hostname,omitempty"`
	ScanID   string `json:"scan_id,omitempty"`
	// SourceFile is set when host and scan ID do not identify the scan.
	SourceFile   string  `json:"source_file,omitempty"`
	ProcessCount int     `json:"process_count"`
	MaxScore     float64 `json:"max_score"`
	EventID      string  `json:"event_id"`
}

// ListProcessScansContext returns the scans that logged processes, the scan
// with the highest process score first. The saved exclusion filters and the
// configured date window do not apply, as for a process tree.
func (e *DuckDBEngine) ListProcessScansContext(ctx context.Context) ([]ProcessScan, bool, error) {
	// A complete identity, host and scan ID, is one scan across imported
	// files; any other is told apart by its source file, as
	// sameSourceScopeSQL does.
	query := `
		WITH processes AS (
			SELECT event_id, object_id, time_kind, score,
			       ` + scanIdentityHostnameSQL + ` AS source_hostname,
			       ` + scanIdentityScanIDSQL + ` AS source_scan_id,
			       COALESCE(source_file, '') AS source_provenance,
			       COALESCE(hostname, '') AS hostname
			FROM events
			WHERE LOWER(TRIM(object_type)) = 'process'
		)
		SELECT MIN(hostname), source_scan_id,
		       CASE WHEN source_hostname <> '' AND source_scan_id <> '' THEN '' ELSE source_provenance END AS source_key,
		       COUNT(DISTINCT object_id), MAX(score),
		       arg_max(event_id, score * 2 + CASE WHEN UPPER(time_kind) = 'CREATED' THEN 1 ELSE 0 END)
		FROM processes
		GROUP BY source_hostname, source_scan_id, source_key
		ORDER BY MAX(score) DESC, source_hostname, source_scan_id, source_key
		LIMIT ` + strconv.Itoa(maxProcessScans+1)
	rows, err := e.db.QueryContext(ctx, query)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	scans := make([]ProcessScan, 0)
	truncated := false
	for rows.Next() {
		if len(scans) == maxProcessScans {
			truncated = true
			break
		}
		var scan ProcessScan
		if err := rows.Scan(&scan.Hostname, &scan.ScanID, &scan.SourceFile, &scan.ProcessCount, &scan.MaxScore, &scan.EventID); err != nil {
			return nil, false, err
		}
		scan.Hostname = strings.TrimSpace(scan.Hostname)
		// The source file is set only for an incomplete identity.
		scan.Key = processScanKey(scan.Hostname, scan.ScanID, scan.SourceFile)
		scans = append(scans, scan)
	}
	return scans, truncated, rows.Err()
}

// ProcessConnection is a socket of a process.
type ProcessConnection struct {
	// Status is LISTEN, ESTABLISHED or another state THOR recorded.
	Status     string `json:"status,omitempty"`
	IP         string `json:"ip,omitempty"`
	Port       int64  `json:"port,omitempty"`
	RemoteIP   string `json:"remote_ip,omitempty"`
	RemotePort int64  `json:"remote_port,omitempty"`
	Protocol   string `json:"protocol,omitempty"`
}

// ProcessHandle is a handle a process holds, such as a mutex or an event.
type ProcessHandle struct {
	Name string `json:"name"`
	Type string `json:"type,omitempty"`
	// Handle is the handle value as THOR wrote it.
	Handle string `json:"handle,omitempty"`
}

// ProcessMemoryFinding is one count of the PE-Sieve report of a process.
type ProcessMemoryFinding struct {
	// Kind is the report's field: implanted, replaced, patched, iat_hooked,
	// hdr_mod, other, suspicious_sections, unreachable_file, skipped or errors.
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

// ProcessMemorySection is a memory range THOR recorded for a process, which
// it does for the ranges a signature matched in.
type ProcessMemorySection struct {
	// Name is the mapped file, empty for memory without one.
	Name        string `json:"name,omitempty"`
	Address     uint64 `json:"address"`
	Size        uint64 `json:"size"`
	Permissions string `json:"permissions"`
	// HasData reports that THOR kept bytes of the range.
	HasData bool `json:"has_data,omitempty"`
}

// ProcessRelatedGroup counts the objects of one type that THOR logged in the
// same scan for the image of a process: its file, earlier starts, a service.
// EventID and Title name the event with the highest score.
type ProcessRelatedGroup struct {
	ObjectType string  `json:"object_type"`
	Objects    int     `json:"objects"`
	Rows       int     `json:"rows"`
	MaxScore   float64 `json:"max_score"`
	EventID    string  `json:"event_id"`
	Title      string  `json:"title,omitempty"`
}

// ProcessDetail is what THOR recorded about one process beyond its place in
// the tree, and what else the scan holds for its image.
type ProcessDetail struct {
	EventID string `json:"event_id"`
	// PID is nil when the object has no valid PID.
	PID     *int64 `json:"pid,omitempty"`
	Name    string `json:"name,omitempty"`
	Image   string `json:"image,omitempty"`
	Session string `json:"session,omitempty"`

	// Signed is THOR's finding on the signature embedded in the image, nil
	// when it read no PE information. Windows signs many system files in a
	// catalogue instead, and those count as not signed here. Signers holds
	// the certificate names of the embedded signatures.
	Signed      *bool    `json:"signed,omitempty"`
	Signers     []string `json:"signers,omitempty"`
	Company     string   `json:"company,omitempty"`
	Description string   `json:"description,omitempty"`
	MD5         string   `json:"md5,omitempty"`
	SHA1        string   `json:"sha1,omitempty"`
	SHA256      string   `json:"sha256,omitempty"`

	// Connections holds the listening sockets first, then the others, each
	// group as THOR wrote it. The counts are those of the whole process when
	// a list was cut to maxProcessDetailItems.
	Connections     []ProcessConnection `json:"connections"`
	ConnectionCount int                 `json:"connection_count"`
	Handles         []ProcessHandle     `json:"handles"`
	HandleCount     int                 `json:"handle_count"`
	ThreadCount     int                 `json:"thread_count"`

	// MemoryFindings holds the non-zero counts of the PE-Sieve report, and
	// MemoryScanned reports that the process has such a report.
	MemoryScanned  bool                   `json:"memory_scanned"`
	MemoryFindings []ProcessMemoryFinding `json:"memory_findings"`
	Sections       []ProcessMemorySection `json:"sections"`
	SectionCount   int                    `json:"section_count"`

	// Related is empty for a process without an image path.
	Related []ProcessRelatedGroup `json:"related"`
}

// GetProcessDetailContext returns the details of the process event eventID.
// The related objects come from the same scan as a process tree does, and
// neither the saved exclusion filters nor the configured date window apply.
func (e *DuckDBEngine) GetProcessDetailContext(ctx context.Context, eventID string) (*ProcessDetail, error) {
	pivot, err := e.GetEventDetailContext(ctx, eventID)
	if err != nil {
		return nil, err
	}
	if !isProcessObjectType(pivot.ObjectType) {
		return nil, ErrProcessTreePivotNotProcess
	}
	// An object that is no JSON still has its event: the details are empty.
	object, _ := parseProcessTreeObject(pivot.RawObject)
	detail := processDetailOf(object)
	detail.EventID = pivot.EventID

	image := strings.ToLower(strings.TrimSpace(object.Image.Path))
	if image == "" {
		return detail, nil
	}
	query := `
		WITH related AS (
			SELECT event_id, object_id, TRIM(object_type) AS object_type, COALESCE(title, '') AS title, score,
			       ` + scanIdentityHostnameSQL + ` AS source_hostname,
			       ` + scanIdentityScanIDSQL + ` AS source_scan_id,
			       COALESCE(source_file, '') AS source_provenance
			FROM events
			WHERE LOWER(TRIM(COALESCE(entity, ''))) = $4
			  AND LOWER(TRIM(object_type)) <> 'process'
		)
		SELECT object_type, COUNT(DISTINCT object_id), COUNT(*), MAX(score),
		       arg_max(event_id, score), arg_max(title, score)
		FROM related
		WHERE 1=1` + sameSourceScopeSQL(1, 2, 3) + `
		GROUP BY object_type
		ORDER BY MAX(score) DESC, object_type`
	rows, err := e.db.QueryContext(ctx, query,
		strings.ToLower(strings.TrimSpace(pivot.Hostname)),
		strings.TrimSpace(pivot.ScanID),
		pivot.SourceFile,
		image,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var group ProcessRelatedGroup
		if err := rows.Scan(&group.ObjectType, &group.Objects, &group.Rows, &group.MaxScore, &group.EventID, &group.Title); err != nil {
			return nil, err
		}
		detail.Related = append(detail.Related, group)
	}
	return detail, rows.Err()
}

// processDetailOf reads the details of a process object.
func processDetailOf(object processTreeObject) *ProcessDetail {
	detail := &ProcessDetail{
		Name:    processDisplayName(object.Name, object.Image.Path),
		Image:   object.Image.Path,
		Session: strings.TrimSpace(object.Session),
		MD5:     object.Image.Hashes.MD5,
		SHA1:    object.Image.Hashes.SHA1,
		SHA256:  object.Image.Hashes.SHA256,

		Connections:    make([]ProcessConnection, 0, len(object.Connections)),
		Handles:        make([]ProcessHandle, 0),
		ThreadCount:    len(object.Threads),
		MemoryFindings: make([]ProcessMemoryFinding, 0),
		Sections:       make([]ProcessMemorySection, 0),
		Related:        make([]ProcessRelatedGroup, 0),
	}
	if object.PID.valid && object.PID.value >= 0 {
		pid := object.PID.value
		detail.PID = &pid
	}
	if info := object.Image.PEInfo; info != nil {
		detail.Signed = info.Signed
		detail.Company = strings.TrimSpace(info.Company)
		detail.Description = strings.TrimSpace(info.Description)
		seen := make(map[string]bool)
		for _, signature := range info.Signatures {
			if name := strings.TrimSpace(signature.CertificateName); name != "" && !seen[name] {
				seen[name] = true
				detail.Signers = append(detail.Signers, name)
			}
		}
	}

	// Listening sockets first; a listen port without a connection of its own
	// becomes one.
	listed := make(map[int64]bool)
	var others []ProcessConnection
	for _, source := range object.Connections {
		connection := ProcessConnection{
			Status:   strings.ToUpper(strings.TrimSpace(source.Status)),
			IP:       strings.TrimSpace(source.IP),
			Protocol: strings.ToUpper(strings.TrimSpace(source.Protocol)),
		}
		if source.Port.valid {
			connection.Port = source.Port.value
		}
		if isListeningConnection(source) {
			listed[connection.Port] = true
			detail.Connections = append(detail.Connections, connection)
			continue
		}
		if hasRemoteAddress(source) {
			connection.RemoteIP = strings.TrimSpace(source.RemoteIP)
			if source.RemotePort.valid {
				connection.RemotePort = source.RemotePort.value
			}
		}
		others = append(others, connection)
	}
	for _, port := range processListenPorts(object) {
		if !listed[port] {
			detail.Connections = append(detail.Connections, ProcessConnection{Status: "LISTEN", Port: port})
		}
	}
	detail.Connections = append(detail.Connections, others...)
	detail.ConnectionCount = len(detail.Connections)
	if len(detail.Connections) > maxProcessDetailItems {
		detail.Connections = detail.Connections[:maxProcessDetailItems]
	}

	detail.HandleCount = len(object.Handles)
	for _, source := range object.Handles {
		if len(detail.Handles) == maxProcessDetailItems {
			break
		}
		handle := ProcessHandle{Name: source.Name, Type: strings.TrimSpace(source.Type)}
		// THOR leaves the value out of a handle it names only.
		if value := strings.Trim(strings.TrimSpace(string(source.Handle)), `"`); value != "" && value != "null" && value != "0" {
			handle.Handle = value
		}
		detail.Handles = append(detail.Handles, handle)
	}

	if report := object.PeSieve; report != nil {
		detail.MemoryScanned = true
		for _, finding := range []ProcessMemoryFinding{
			{"implanted", report.Implanted},
			{"replaced", report.Replaced},
			{"patched", report.Patched},
			{"iat_hooked", report.IATHooked},
			{"hdr_mod", report.HeaderModified},
			{"other", report.Other},
			{"suspicious_sections", report.SuspiciousSections},
			{"unreachable_file", report.UnreachableFile},
			{"skipped", report.Skipped},
			{"errors", report.Errors},
		} {
			if finding.Count > 0 {
				detail.MemoryFindings = append(detail.MemoryFindings, finding)
			}
		}
	}

	detail.SectionCount = len(object.Sections)
	for _, source := range object.Sections {
		if len(detail.Sections) == maxProcessDetailItems {
			break
		}
		permissions := []byte("---")
		if source.Permissions.Readable {
			permissions[0] = 'r'
		}
		if source.Permissions.Writable {
			permissions[1] = 'w'
		}
		if source.Permissions.Executable {
			permissions[2] = 'x'
		}
		detail.Sections = append(detail.Sections, ProcessMemorySection{
			Name:        source.Name,
			Address:     source.Address,
			Size:        source.Size,
			Permissions: string(permissions),
			HasData:     len(source.SparseData) > 0 && string(source.SparseData) != "null",
		})
	}
	return detail
}
