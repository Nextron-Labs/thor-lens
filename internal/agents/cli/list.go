package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/spf13/cobra"
)

var listCmd = &cobra.Command{
	Use:   "list",
	Short: "List available scenarios",
	Long: `List all valid scenario YAML files in a directory.

Examples:
  thorlens-agents list --scenario-dir ./scenarios/`,
	RunE: runList,
}

var listScenarioDir string

func init() {
	listCmd.Flags().StringVar(&listScenarioDir, "scenario-dir", "", "Path to directory containing scenario files (required)")
	listCmd.MarkFlagRequired("scenario-dir")
}

func runList(cmd *cobra.Command, args []string) error {
	if listScenarioDir == "" {
		return fmt.Errorf("--scenario-dir is required")
	}
	// The scenario package treats a missing directory as an empty one.
	if _, err := os.Stat(listScenarioDir); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("scenario directory does not exist: %s", listScenarioDir)
	}

	// Use ValidateScenarioDir for recursive search (includes subdirectories)
	validFiles, errors := scenario.ValidateScenarioDir(listScenarioDir)

	// Show validation errors but don't fail
	if len(errors) > 0 {
		fmt.Printf("⚠️  Validation errors:\n")
		for _, err := range errors {
			fmt.Printf("   %v\n", err)
		}
		fmt.Println()
	}

	var scenarios []scenarioInfo

	for _, path := range validFiles {
		sc, err := scenario.LoadScenario(path)
		if err != nil {
			// Skip invalid scenarios, but don't error
			continue
		}

		scenarios = append(scenarios, scenarioInfo{
			Path:        path,
			Name:        sc.Name,
			Description: sc.Description,
			Version:     sc.Version,
			Steps:       len(sc.Steps),
		})
	}

	if len(scenarios) == 0 {
		fmt.Printf("No valid scenarios found in %s\n", listScenarioDir)
		return nil
	}

	fmt.Printf("Found %d scenario(s) in %s:\n\n", len(scenarios), listScenarioDir)
	for _, sc := range scenarios {
		fmt.Printf("📄 %s\n", sc.Path)
		fmt.Printf("   Name: %s\n", sc.Name)
		if sc.Description != "" {
			fmt.Printf("   Description: %s\n", sc.Description)
		}
		if sc.Version != "" {
			fmt.Printf("   Version: %s\n", sc.Version)
		}
		fmt.Printf("   Steps: %d\n", sc.Steps)
		fmt.Println()
	}

	return nil
}

type scenarioInfo struct {
	Path        string
	Name        string
	Description string
	Version     string
	Steps       int
}
