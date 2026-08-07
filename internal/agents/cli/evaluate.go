package cli

import (
	"encoding/json"
	"fmt"

	"github.com/NextronSystems/thor-lens/internal/agents/evaluation"
	"github.com/spf13/cobra"
)

var (
	evaluateCaseDir        string
	evaluateRunID          string
	evaluateGroundTruth    string
	evaluateRequireSuccess bool
)

var evaluateCmd = &cobra.Command{
	Use:   "evaluate",
	Short: "Evaluate one agent run against object-based ground truth",
	RunE: func(cmd *cobra.Command, args []string) error {
		report, err := evaluation.EvaluateRun(evaluateCaseDir, evaluateRunID, evaluateGroundTruth)
		if err != nil {
			return err
		}
		encoded, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return fmt.Errorf("encode evaluation report: %w", err)
		}
		fmt.Println(string(encoded))
		if evaluateRequireSuccess && !report.Passed {
			return fmt.Errorf("agent run did not meet the ground-truth success criteria")
		}
		return nil
	},
}

func init() {
	evaluateCmd.Flags().StringVar(&evaluateCaseDir, "case", "", "Path to the imported case directory (required)")
	evaluateCmd.Flags().StringVar(&evaluateRunID, "run-id", "", "Agent run ID whose attributed annotations should be evaluated (required)")
	evaluateCmd.Flags().StringVar(&evaluateGroundTruth, "ground-truth", "", "Path to ground-truth YAML (required)")
	evaluateCmd.Flags().BoolVar(&evaluateRequireSuccess, "require-success", false, "Return a non-zero exit status when criteria are not met")
	_ = evaluateCmd.MarkFlagRequired("case")
	_ = evaluateCmd.MarkFlagRequired("run-id")
	_ = evaluateCmd.MarkFlagRequired("ground-truth")
	rootCmd.AddCommand(evaluateCmd)
}
