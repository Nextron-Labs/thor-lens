package timeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// CaseMeta contains metadata about an imported case
type CaseMeta struct {
	CaseName          string           `json:"case_name"`
	SourceFile        string           `json:"source_file"`
	ImportTime        time.Time        `json:"import_time"`
	ToolVersion       string           `json:"tool_version"`
	InputLines        int64            `json:"input_lines"`
	InputBytes        int64            `json:"input_bytes"`
	NormalizedLines   int64            `json:"normalized_lines,omitempty"`
	FallbackLines     int64            `json:"fallback_lines,omitempty"`
	ParseErrors       int64            `json:"parse_errors"`
	TimestampErrors   int64            `json:"timestamp_errors,omitempty"`
	ImportDiagnostics int64            `json:"import_diagnostics,omitempty"`
	ParseErrorReport  string           `json:"parse_error_report,omitempty"`
	TimelineRows      int64            `json:"timeline_rows"`
	UntimedRows       int64            `json:"untimed_rows,omitempty"`
	ExtractedLogTimes int64            `json:"extracted_log_times,omitempty"`
	LogTimezone       string           `json:"log_timezone,omitempty"`
	ObjectTypeCounts  map[string]int64 `json:"object_type_counts"`
	MinTs             *time.Time       `json:"min_ts,omitempty"`
	MaxTs             *time.Time       `json:"max_ts,omitempty"`
	SourceFiles       []string         `json:"source_files,omitempty"`
	SourceFormat      string           `json:"source_format,omitempty"`
	Hostnames         []string         `json:"hostnames,omitempty"`
	SkippedFiles      []string         `json:"skipped_files,omitempty"`
}

// Save writes the metadata to meta.json in the case directory
func (m *CaseMeta) Save(caseDir string) error {
	path := filepath.Join(caseDir, "meta.json")
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

// LoadCaseMeta reads metadata from a case directory
func LoadCaseMeta(caseDir string) (*CaseMeta, error) {
	path := filepath.Join(caseDir, "meta.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var meta CaseMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, err
	}
	return &meta, nil
}
