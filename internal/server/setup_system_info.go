package server

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// The launcher exposes a deliberate subset of Init information. In particular,
// invocation arguments, license details, and raw records stay out of this API.
type caseSystemInfo struct {
	Hostname   string                 `json:"hostname"`
	ObservedAt *time.Time             `json:"observed_at,omitempty"`
	System     *caseSystemSnapshot    `json:"system,omitempty"`
	Scan       *caseInvocationSummary `json:"scan,omitempty"`
}

type caseSystemSnapshot struct {
	Hostname    string                 `json:"hostname,omitempty"`
	Domain      string                 `json:"domain,omitempty"`
	Platform    map[string]string      `json:"platform,omitempty"`
	SystemType  string                 `json:"system_type,omitempty"`
	CPUCount    *int64                 `json:"cpu_count,omitempty"`
	Memory      *int64                 `json:"memory,omitempty"`
	Uptime      *int64                 `json:"uptime,omitempty"`
	Timezone    string                 `json:"timezone,omitempty"`
	Language    string                 `json:"language,omitempty"`
	Interfaces  []caseNetworkInterface `json:"interfaces,omitempty"`
	MountPoints []caseMountPoint       `json:"mount_points,omitempty"`
}

type caseNetworkInterface struct {
	Name        string `json:"name,omitempty"`
	IPAddress   string `json:"ip_address,omitempty"`
	IPv6Address string `json:"ipv6_address,omitempty"`
	MACAddress  string `json:"mac_address,omitempty"`
}

type caseMountPoint struct {
	FSType string `json:"fs_type,omitempty"`
	Source string `json:"source,omitempty"`
	Target string `json:"target,omitempty"`
	Class  string `json:"class,omitempty"`
}

type caseInvocationSummary struct {
	ScanID         string            `json:"scan_id,omitempty"`
	Versions       map[string]string `json:"versions,omitempty"`
	User           string            `json:"user,omitempty"`
	Elevated       *bool             `json:"elevated,omitempty"`
	ActiveModules  []string          `json:"active_modules,omitempty"`
	ActiveFeatures []string          `json:"active_features,omitempty"`
	Threads        *int64            `json:"threads,omitempty"`
	CPULimit       *int64            `json:"cpu_limit,omitempty"`
	FileSizeLimit  *int64            `json:"file_size_limit,omitempty"`
	Timeout        *int64            `json:"timeout,omitempty"`
}

func (h *caseHost) handleCaseSystemInfo(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	caseDir, err := h.caseDirForName(name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	root, err := os.OpenRoot(h.casesDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not open cases directory")
		return
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil {
		if os.IsNotExist(err) {
			writeError(w, http.StatusNotFound, "case not found")
		} else {
			writeError(w, http.StatusInternalServerError, "could not inspect case")
		}
		return
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		writeError(w, http.StatusBadRequest, "case is not a regular case directory")
		return
	}
	caseRoot, err := root.OpenRoot(name)
	if err != nil {
		writeError(w, http.StatusBadRequest, "case is not a valid case directory")
		return
	}
	defer caseRoot.Close()
	if !isRemovableCase(caseRoot) {
		writeError(w, http.StatusBadRequest, "case is not a valid case directory")
		return
	}
	data, err := caseRoot.ReadFile("meta.json")
	var meta timeline.CaseMeta
	if err != nil || json.Unmarshal(data, &meta) != nil {
		writeError(w, http.StatusBadRequest, "could not read case metadata")
		return
	}
	hostname, ok := singleCaseHostname(meta.Hostnames)
	if !ok {
		writeError(w, http.StatusConflict, "system details require a case with exactly one known host")
		return
	}
	engine, err := storage.NewDuckDBEngineWithOptions(caseDir, h.cfg.QueryOptions())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not read case evidence")
		return
	}
	defer engine.Close()
	hostnames, records, err := engine.GetCaseInitRecordsContext(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not read case system information")
		return
	}
	for _, candidate := range hostnames {
		if !strings.EqualFold(strings.TrimSpace(candidate), hostname) {
			writeError(w, http.StatusConflict, "case evidence contains more than one host")
			return
		}
	}
	result, ok := summarizeCaseInit(hostname, records)
	if !ok {
		writeError(w, http.StatusConflict, "Init information does not identify the case's single host")
		return
	}
	writeJSON(w, result)
}

func singleCaseHostname(hostnames []string) (string, bool) {
	var hostname string
	for _, candidate := range hostnames {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if hostname != "" && !strings.EqualFold(hostname, candidate) {
			return "", false
		}
		hostname = candidate
	}
	return hostname, hostname != ""
}

func summarizeCaseInit(hostname string, records []storage.CaseInitRecord) (caseSystemInfo, bool) {
	result := caseSystemInfo{Hostname: hostname}
	type snapshot struct {
		record storage.CaseInitRecord
		system *caseSystemSnapshot
		scan   *caseInvocationSummary
	}
	var snapshots []*snapshot
	var current *snapshot
	var sourceFile string
	for _, record := range records {
		if record.SourceFile != sourceFile || record.Module == "Startup" {
			current = nil
			sourceFile = record.SourceFile
		}
		if record.Module != "Init" {
			continue
		}
		switch record.ObjectType {
		case "system information":
			// A new system record is also a boundary if it is malformed, so its
			// invocation cannot attach to the preceding snapshot accidentally.
			current = nil
			var system caseSystemSnapshot
			if json.Unmarshal([]byte(record.RawObject), &system) != nil {
				continue
			}
			system.Hostname = strings.TrimSpace(system.Hostname)
			if system.Hostname == "" {
				continue
			}
			if !strings.EqualFold(system.Hostname, hostname) {
				return result, false
			}
			current = &snapshot{record: record, system: &system}
			snapshots = append(snapshots, current)
		case "THOR invocation information":
			if current == nil || current.scan != nil || record.SourceLine <= current.record.SourceLine ||
				(record.Hostname != "" && !strings.EqualFold(strings.TrimSpace(record.Hostname), hostname)) {
				continue
			}
			var scan caseInvocationSummary
			if json.Unmarshal([]byte(record.RawObject), &scan) != nil {
				continue
			}
			if current.record.ScanID != "" && current.record.ScanID != scan.ScanID {
				continue
			}
			current.scan = &scan
		}
	}
	var latest *snapshot
	for _, candidate := range snapshots {
		if latest == nil || (candidate.record.ObservedAt != nil &&
			(latest.record.ObservedAt == nil || candidate.record.ObservedAt.After(*latest.record.ObservedAt))) {
			latest = candidate
		}
	}
	if latest != nil {
		result.System = latest.system
		result.Scan = latest.scan
		result.ObservedAt = latest.record.ObservedAt
	}
	return result, true
}
