package llm

import (
	"strings"
	"testing"
)

func TestInvestigationPromptsDescribeEngineSyntaxWithoutClaimingToolAccess(t *testing.T) {
	prompts := map[string]string{
		"parse mission":  ParseMissionSystemPrompt,
		"analyze event":  AnalyzeEventSystemPrompt,
		"decide actions": DecideActionsSystemPrompt,
	}

	for name, prompt := range prompts {
		t.Run(name, func(t *testing.T) {
			lower := strings.ToLower(prompt)
			if !strings.Contains(prompt, "ENGINE-SUPPORTED QUERY SYNTAX") {
				t.Fatal("prompt does not identify query syntax as engine-supported")
			}
			if !strings.Contains(prompt, "You cannot execute MCP tools during this model call") {
				t.Fatal("prompt does not explicitly deny direct tool access")
			}

			for _, misleading := range []string{
				"available mcp tools",
				"use this to",
				"you can call",
				"you can run",
				"call the tool",
				"tool-call",
				"mcp tool calls",
			} {
				if strings.Contains(lower, misleading) {
					t.Fatalf("prompt contains misleading direct-tool language %q", misleading)
				}
			}

			for _, querySyntax := range []string{
				"get_high_score_events(",
				"search_events(",
				"get_events_around_time(",
				"find_related_events(",
			} {
				if !strings.Contains(prompt, querySyntax) {
					t.Fatalf("prompt lost engine query syntax %q", querySyntax)
				}
			}
		})
	}
}
