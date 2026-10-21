package timeline

import "encoding/json"

// AuditRecord represents a THOR audit trail object envelope. Legacy records
// omit Type and LogVersion; newer v3 files also contain THOR audit messages.
type AuditRecord struct {
	Type       string `json:"type"`
	LogVersion string `json:"log_version"`

	// ID is the unique identifier (UUID or type-prefixed path)
	ID string `json:"id"`

	// Object contains the reportable object being audited
	// Parsed lazily to allow type-specific handling
	Object json.RawMessage `json:"object"`

	// Timestamps is a map of timestamp kind to ISO 8601 value
	// e.g., {"CREATED": "2026-01-08T14:05:07Z", "MODIFIED": "..."}
	Timestamps map[string]string `json:"timestamps"`

	// Reasons contains detection reasons (may be null)
	Reasons json.RawMessage `json:"reasons"`

	// References contains cross-references to other objects (may be null)
	References json.RawMessage `json:"references"`
}

// ObjectHeader extracts just the type field from the object
type ObjectHeader struct {
	Type string `json:"type"`
}

// GetObjectType extracts the object.type value for routing
func (r *AuditRecord) GetObjectType() (string, error) {
	var header ObjectHeader
	if err := json.Unmarshal(r.Object, &header); err != nil {
		return "", err
	}
	return header.Type, nil
}
