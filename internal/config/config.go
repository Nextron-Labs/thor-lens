package config

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// UIConfig holds user-configurable UI settings
type UIConfig struct {
	TimelineMinDate    string `json:"timeline_min_date"`    // Minimum date for timeline (default: 2000-01-01)
	TimelineFutureDays int    `json:"timeline_future_days"` // Max days into future (default: 7)
}

// DefaultUIConfig returns the default UI configuration
func DefaultUIConfig() UIConfig {
	return UIConfig{
		TimelineMinDate:    "2000-01-01T00:00:00Z",
		TimelineFutureDays: 7,
	}
}

// UIConfigPath returns the path of the UI config file of a case directory.
func UIConfigPath(caseDir string) string {
	return filepath.Join(caseDir, "ui_config.json")
}

// LoadUIConfig loads UI config from case directory, or returns defaults
func LoadUIConfig(caseDir string) UIConfig {
	data, err := os.ReadFile(UIConfigPath(caseDir))
	if err != nil {
		return DefaultUIConfig()
	}

	var cfg UIConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return DefaultUIConfig()
	}
	return cfg
}
