package llm

import (
	"strings"
	"testing"
)

func TestEventPromptsTreatMissingEvidenceAsUncertainty(t *testing.T) {
	for name, prompt := range map[string]string{
		"analyze": AnalyzeEventSystemPrompt,
		"decide":  DecideActionsSystemPrompt,
	} {
		t.Run(name, func(t *testing.T) {
			lower := strings.Join(strings.Fields(strings.ToLower(prompt)), " ")
			for _, rule := range []string{
				"investigation_context.evidence_gaps",
				"missing, not absent",
				"lower the confidence",
				"never conclude that related activity does not exist",
			} {
				if !strings.Contains(lower, rule) {
					t.Fatalf("%s prompt does not explain incomplete-evidence rule %q", name, rule)
				}
			}
		})
	}
}
