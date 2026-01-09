package timeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// CaseMeta contains metadata about an imported case
type CaseMeta struct {
	CaseName         string            `json:"case_name"`
	SourceFile       string            `json:"source_file"`
	ImportTime       time.Time         `json:"import_time"`
	ToolVersion      string            `json:"tool_version"`
	InputLines       int64             `json:"input_lines"`
	InputBytes       int64             `json:"input_bytes"`
	ParseErrors      int64             `json:"parse_errors"`
	TimelineRows     int64             `json:"timeline_rows"`
	ObjectTypeCounts map[string]int64  `json:"object_type_counts"`
	MinTs            *time.Time        `json:"min_ts,omitempty"`
	MaxTs            *time.Time        `json:"max_ts,omitempty"`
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

