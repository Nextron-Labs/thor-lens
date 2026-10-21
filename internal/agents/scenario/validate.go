package scenario

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ValidateScenarioFile validates a scenario YAML file
func ValidateScenarioFile(path string) error {
	// Check file exists and has .yaml/.yml extension
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".yaml" && ext != ".yml" {
		return fmt.Errorf("scenario file must have .yaml or .yml extension")
	}

	// Load and validate
	scenario, err := LoadScenario(path)
	if err != nil {
		return fmt.Errorf("failed to load scenario: %w", err)
	}

	if err := scenario.Validate(); err != nil {
		return fmt.Errorf("scenario validation failed: %w", err)
	}

	return nil
}

// ValidateScenarioDir validates all scenario files in a directory recursively
// Searches subdirectories like built-in/ and custom/
// Skips sub-directories that start with "." or "test-" (for test fixtures);
// dir itself is always scanned, whatever it is called ("." included)
// Returns empty list (not error) if directory doesn't exist
func ValidateScenarioDir(dir string) ([]string, []error) {
	var allValidFiles []string
	var allErrors []error

	// Check if directory exists - if not, return empty (not an error)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return []string{}, []error{}
	}

	// Recursively walk directory
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			// Skip errors for individual files/dirs, continue walking
			return nil
		}

		// Skip sub-directories that start with "." or "test-" (for test
		// fixtures), but never the walk root: its name is the caller's choice
		if info.IsDir() {
			name := info.Name()
			if path != dir && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "test-")) {
				return filepath.SkipDir
			}
			return nil
		}

		// Check if it's a YAML file
		ext := strings.ToLower(filepath.Ext(path))
		if ext != ".yaml" && ext != ".yml" {
			return nil
		}

		// Validate the scenario file
		if err := ValidateScenarioFile(path); err != nil {
			allErrors = append(allErrors, fmt.Errorf("%s: %w", path, err))
		} else {
			allValidFiles = append(allValidFiles, path)
		}

		return nil
	})

	if err != nil {
		allErrors = append(allErrors, fmt.Errorf("failed to walk directory: %w", err))
	}

	return allValidFiles, allErrors
}
