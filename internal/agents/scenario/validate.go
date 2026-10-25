package scenario

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ValidateScenarioFile validates a scenario YAML file
func ValidateScenarioFile(path string) error {
	_, err := loadScenarioFile(path)
	return err
}

// loadScenarioFile loads a scenario YAML file and validates it.
func loadScenarioFile(path string) (*Scenario, error) {
	// Check file exists and has .yaml/.yml extension
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".yaml" && ext != ".yml" {
		return nil, fmt.Errorf("scenario file must have .yaml or .yml extension")
	}

	// Load and validate
	scenario, err := LoadScenario(path)
	if err != nil {
		return nil, fmt.Errorf("failed to load scenario: %w", err)
	}

	if err := scenario.Validate(); err != nil {
		return nil, fmt.Errorf("scenario validation failed: %w", err)
	}

	return scenario, nil
}

// LoadedScenario is a scenario file that LoadDir loaded and validated.
type LoadedScenario struct {
	Path     string
	Scenario *Scenario
}

// ValidateScenarioDir validates all scenario files in a directory recursively
// and returns the paths of the valid ones; see LoadDir.
func ValidateScenarioDir(dir string) ([]string, []error) {
	scenarios, errs := LoadDir(dir)
	var paths []string
	for _, loaded := range scenarios {
		paths = append(paths, loaded.Path)
	}
	return paths, errs
}

// LoadDir loads and validates all scenario files in a directory recursively
// Searches subdirectories like built-in/ and custom/
// Skips sub-directories that start with "." or "test-" (for test fixtures);
// dir itself is always scanned, whatever it is called ("." included)
// Returns empty list (not error) if directory doesn't exist
func LoadDir(dir string) ([]LoadedScenario, []error) {
	var allScenarios []LoadedScenario
	var allErrors []error

	// Check if directory exists - if not, return empty (not an error)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return []LoadedScenario{}, []error{}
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
		if scenario, err := loadScenarioFile(path); err != nil {
			allErrors = append(allErrors, fmt.Errorf("%s: %w", path, err))
		} else {
			allScenarios = append(allScenarios, LoadedScenario{Path: path, Scenario: scenario})
		}

		return nil
	})

	if err != nil {
		allErrors = append(allErrors, fmt.Errorf("failed to walk directory: %w", err))
	}

	return allScenarios, allErrors
}
