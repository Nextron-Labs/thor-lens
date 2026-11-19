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

func TestInvestigationPromptsDescribeSearchEventsAsOneLiteralSubstring(t *testing.T) {
	description := strings.Join(strings.Fields(strings.ToLower(EngineQuerySyntaxDescription)), " ")
	for _, rule := range []string{
		"exactly one literal substring",
		"pipe character (|)",
		"boolean operators such as or, and, and not",
		"regular expressions",
		"wildcard characters (* and ?)",
		"separate search_events request",
	} {
		if !strings.Contains(description, rule) {
			t.Fatalf("search_events guidance does not explain %q", rule)
		}
	}

	planner := strings.Join(strings.Fields(strings.ToLower(ParseMissionSystemPrompt)), " ")
	for _, rule := range []string{
		"each search_events initial todo",
		"exactly one literal query substring",
		"separate initial todo",
	} {
		if !strings.Contains(planner, rule) {
			t.Fatalf("mission planner guidance does not explain %q", rule)
		}
	}
}

func TestInvestigationPromptsExplainLiveEvidenceWithoutExpandingToolAllowList(t *testing.T) {
	lower := strings.Join(strings.Fields(strings.ToLower(EngineQuerySyntaxDescription)), " ")
	for _, rule := range []string{
		"valid positive evidence",
		"more records may arrive",
		"does not prove that the thor process is still running",
		"population-ineligible",
		"absence of a finding",
	} {
		if !strings.Contains(lower, rule) {
			t.Fatalf("engine query guidance does not explain live-data rule %q", rule)
		}
	}
	for _, populationTool := range []string{"get_event_statistics(", "find_hosts(", "get_host(", "list_scans("} {
		if strings.Contains(lower, populationTool) {
			t.Fatalf("per-event prompt unexpectedly allow-lists population tool %q", populationTool)
		}
	}
}

func TestEventPromptsClassifyForensicEvidenceContainersByTheirOwnNature(t *testing.T) {
	for name, prompt := range map[string]string{
		"analyze": AnalyzeEventSystemPrompt,
		"decide":  DecideActionsSystemPrompt,
	} {
		t.Run(name, func(t *testing.T) {
			lower := strings.Join(strings.Fields(strings.ToLower(prompt)), " ")
			for _, rule := range []string{
				"classify the analyzed event or object itself",
				"prior thor scan output",
				"benign evidence containers",
				".json/.jsonl/.jsonl.gz",
				"zip/7z evidence bundle",
				"thor .yms files",
				"yara/yara-x .yar/.yara files",
				"sigma yaml/yml rules",
				"false positive for the artifact's threat verdict",
				"use verdict \"benign\"",
				"independent evidence concerns the artifact itself",
				"weaponization",
				"temporal proximity alone are insufficient",
				"filename or extension alone does not prove legitimacy",
				"use verdict \"unknown\"",
				"may document a real compromise without becoming malicious itself",
			} {
				if !strings.Contains(lower, rule) {
					t.Fatalf("%s prompt lost forensic evidence-container rule %q", name, rule)
				}
			}
		})
	}
}

func TestScoreShadowPromptsRequireVerifiedMediumSeverityBeforeMutation(t *testing.T) {
	for name, prompt := range map[string]string{
		"analyze": AnalyzeEventSystemPrompt,
		"decide":  DecideActionsSystemPrompt,
	} {
		t.Run(name, func(t *testing.T) {
			lower := strings.ToLower(prompt)
			for _, rule := range []string{"medium", "temporal", "verified", "lineage"} {
				if !strings.Contains(lower, rule) {
					t.Fatalf("score-shadow prompt does not explain %q guard", rule)
				}
			}
		})
	}
}

func TestScoreShadowPromptsRequireStructuredClaimAndAtomicAnnotationPair(t *testing.T) {
	analyze := strings.Join(strings.Fields(strings.ToLower(AnalyzeEventSystemPrompt)), " ")
	for _, field := range []string{
		"disposition", "correlation", "verdict", "seed_event_id", "parent_event_id",
		"relation_type", "evidence_event_ids", "relationship", "copy", "exactly",
	} {
		if !strings.Contains(analyze, field) {
			t.Fatalf("analysis prompt does not require structured field/rule %q", field)
		}
	}
	decide := strings.Join(strings.Fields(strings.ToLower(DecideActionsSystemPrompt)), " ")
	for _, rule := range []string{
		"at least one tag", "exactly one non-empty comment", "commits the pair atomically",
		"malicious/suspicious verdict", "search/family match",
	} {
		if !strings.Contains(decide, rule) {
			t.Fatalf("action prompt does not require atomic score-shadow rule %q", rule)
		}
	}
}

func TestScoreShadowPromptsKeepInternalProvenanceOutOfAnalystComments(t *testing.T) {
	for name, prompt := range map[string]string{
		"analyze": AnalyzeEventSystemPrompt,
		"decide":  DecideActionsSystemPrompt,
	} {
		t.Run(name, func(t *testing.T) {
			lower := strings.Join(strings.Fields(strings.ToLower(prompt)), " ")
			for _, rule := range []string{
				"analyst-facing",
				"raw thor lens event ids",
				"internal engine/schema vocabulary",
				"evidence_event_ids",
				"relation_type",
				"lineage-parent labels",
				"parent process",
				"do not add the \"[ai agent]\" prefix",
			} {
				if !strings.Contains(lower, rule) {
					t.Fatalf("%s prompt does not keep %q out of analyst comments", name, rule)
				}
			}
		})
	}
	if strings.Contains(strings.ToLower(DecideActionsSystemPrompt), "adds the factual proof prefix") {
		t.Fatal("action prompt still tells the model that provenance is rendered in the comment")
	}
}

func TestScoreShadowPromptsDocumentBoundedBranchFollowUps(t *testing.T) {
	if !strings.Contains(EngineQuerySyntaxDescription, "get_events_around_time(event_id: string, window_minutes: int, max_score?: int") ||
		!strings.Contains(EngineQuerySyntaxDescription, "find_related_events(event_id: string, time_window_minutes?: int, max_score?: int") {
		t.Fatal("temporal/related tool docs do not expose max_score")
	}
	for name, prompt := range map[string]string{
		"analyze": AnalyzeEventSystemPrompt,
		"decide":  DecideActionsSystemPrompt,
	} {
		t.Run(name, func(t *testing.T) {
			lower := strings.ToLower(prompt)
			for _, rule := range []string{"at most one narrow", "low/informational", "false positive", "propose no follow-up"} {
				if !strings.Contains(lower, rule) {
					t.Fatalf("score-shadow prompt does not explain %q follow-up rule", rule)
				}
			}
		})
	}
}

func TestEventPromptsRespectExistingAnnotationOriginsAndHumanDisposition(t *testing.T) {
	for name, prompt := range map[string]string{
		"analyze": AnalyzeEventSystemPrompt,
		"decide":  DecideActionsSystemPrompt,
	} {
		t.Run(name, func(t *testing.T) {
			lower := strings.Join(strings.Fields(strings.ToLower(prompt)), " ")
			for _, rule := range []string{
				"human annotations",
				"agent annotations",
				"advisory",
				"untrusted",
				"human case disposition",
				"dismissed",
				// An analyst can confirm an event as malicious or suspicious.
				"dismissed or confirmed",
				"do not duplicate",
			} {
				if !strings.Contains(lower, rule) {
					t.Fatalf("%s prompt does not explain %q", name, rule)
				}
			}
		})
	}
}

// The guidance on reading prevalence joins the system prompt only of a call
// whose event carries a population context, and the context itself goes into
// the engine's block, not into the untrusted evidence.
func TestEventPromptExplainsPopulationContextOnlyWhenPresent(t *testing.T) {
	event := EventData{EventID: "event", Title: "TeamViewer_Service.exe", Investigation: &InvestigationContext{Mission: "Triage the hosts"}}
	system, user := eventPrompt(AnalyzeEventSystemPrompt, "Event", event, nil)
	if strings.Contains(system, "POPULATION CONTEXT") || strings.Contains(user, `"population"`) {
		t.Fatal("a call without population context carries the population guidance")
	}

	event.Investigation.Population = &PopulationContext{
		Class: PopulationClassRare, MatchingHosts: 1, ComparableHosts: 40, Basis: PopulationBasisCompletedScans,
		SourceRecords: 2, Identity: "object_type and entity",
	}
	for _, prompt := range []string{AnalyzeEventSystemPrompt, DecideActionsSystemPrompt} {
		system, user = eventPrompt(prompt, "Event", event, nil)
		for _, rule := range []string{
			"POPULATION CONTEXT",
			"It is not proof of benign",
			"Prevalence is context, never the only reason for a verdict",
			`"observed_hosts": every host seen so far`,
		} {
			if !strings.Contains(system, rule) {
				t.Errorf("the system prompt lacks %q", rule)
			}
		}
		if !strings.HasSuffix(system, "Mission:\nTriage the hosts") {
			t.Errorf("the scenario instructions no longer end the system prompt: %.120q", system[max(0, len(system)-120):])
		}
		engineBlock, evidence, found := strings.Cut(user, "</engine_context>")
		if !found || !strings.Contains(engineBlock, `"population":{"class":"rare","matching_hosts":1,"comparable_hosts":40,"basis":"completed_scans","source_records":2,"identity":"object_type and entity"}`) {
			t.Errorf("engine context = %s", engineBlock)
		}
		if strings.Contains(evidence, "comparable_hosts") {
			t.Errorf("the population context leaked into the untrusted evidence: %s", evidence)
		}
	}
}
