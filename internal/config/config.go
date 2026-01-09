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

// LoadUIConfig loads UI config from case directory, or returns defaults
func LoadUIConfig(caseDir string) UIConfig {
	configPath := filepath.Join(caseDir, "ui_config.json")
	data, err := os.ReadFile(configPath)
	if err != nil {
		return DefaultUIConfig()
	}

	var cfg UIConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return DefaultUIConfig()
	}
	return cfg
}

// SaveUIConfig saves UI config to case directory
func SaveUIConfig(caseDir string, cfg UIConfig) error {
	configPath := filepath.Join(caseDir, "ui_config.json")
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(configPath, data, 0644)
}

// DefaultCasesDir returns the default directory for cases
func DefaultCasesDir() string {
	return "cases"
}

// CasePath returns the full path to a case directory
func CasePath(caseName string) string {
	return filepath.Join(DefaultCasesDir(), caseName)
}

// EnsureCaseDir creates the case directory structure if it doesn't exist
func EnsureCaseDir(caseDir string) error {
	eventsDir := filepath.Join(caseDir, "events")
	return os.MkdirAll(eventsDir, 0755)
}

