package cli

import (
	"fmt"
	"os"

	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/spf13/cobra"
)

var validateCmd = &cobra.Command{
	Use:   "validate",
	Short: "Validate a scenario YAML file",
	Long: `Validate a scenario YAML file for syntax and schema correctness.

Examples:
  thorlens-agents validate --scenario ./scenarios/built-in/top-score-neighborhood.yaml
  thorlens-agents validate --scenario-dir ./scenarios/`,
	RunE: runValidate,
}

var (
	validateScenarioFile string
	validateScenarioDir  string
)

func init() {
	validateCmd.Flags().StringVar(&validateScenarioFile, "scenario", "", "Path to scenario YAML file")
	validateCmd.Flags().StringVar(&validateScenarioDir, "scenario-dir", "", "Path to directory containing scenario files")
	validateCmd.MarkFlagsOneRequired("scenario", "scenario-dir")
}

// runValidate ends with exit status 1 for scenarios that do not validate, after
// printing why.
func runValidate(cmd *cobra.Command, args []string) error {
	if validateScenarioFile != "" {
		if err := scenario.ValidateScenarioFile(validateScenarioFile); err != nil {
			fmt.Fprintf(os.Stderr, "❌ Validation failed: %v\n", err)
			return exitWith(cmd, exitFailure, err)
		}
		fmt.Printf("✅ Scenario '%s' is valid\n", validateScenarioFile)
		return nil
	}

	if validateScenarioDir != "" {
		validFiles, errors := scenario.ValidateScenarioDir(validateScenarioDir)

		if len(errors) > 0 {
			fmt.Fprintf(os.Stderr, "\n❌ Validation errors:\n")
			for _, err := range errors {
				fmt.Fprintf(os.Stderr, "  %v\n", err)
			}
		}

		// An empty or missing directory must not pass: CI would otherwise not
		// notice a renamed or emptied scenario directory.
		if len(validFiles) == 0 && len(errors) == 0 {
			fmt.Fprintf(os.Stderr, "no scenario files found in %s\n", validateScenarioDir)
			return exitWith(cmd, exitFailure, fmt.Errorf("no scenario files found in %s", validateScenarioDir))
		}

		if len(validFiles) > 0 {
			fmt.Printf("\n✅ Valid scenarios (%d):\n", len(validFiles))
			for _, file := range validFiles {
				fmt.Printf("  %s\n", file)
			}
		}

		if len(errors) > 0 {
			return exitWith(cmd, exitFailure, fmt.Errorf("%d scenario file(s) do not validate", len(errors)))
		}

		return nil
	}

	return usageErrorf("either --scenario or --scenario-dir must be specified")
}
