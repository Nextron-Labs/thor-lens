package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

type redactionRecordingModel struct {
	assessmentVerdictModel
	analyzed       llm.EventData
	context        []llm.EventData
	decided        llm.EventData
	goals          []llm.GoalData
	progress       *llm.ProgressState
	mission        string
	claimTransform func(*llm.CorrelationAssessment)
}

func (m *redactionRecordingModel) ParseMission(_ context.Context, mission string) (*llm.MissionPlan, error) {
	m.mission = mission
	return &llm.MissionPlan{InitialTodos: []llm.TodoData{{Type: "query", Description: "Find seeds", Priority: 1, Query: "get_high_score_events(min_score=75, limit=10)"}}}, nil
}

func (m *redactionRecordingModel) AnalyzeEvent(ctx context.Context, event llm.EventData, context []llm.EventData) (*llm.Analysis, error) {
	m.analyzed, m.context = event, context
	analysis, err := m.assessmentVerdictModel.AnalyzeEvent(ctx, event, context)
	if event.Investigation != nil && event.Investigation.ScoreShadow {
		lineage := event.Investigation
		analysis.Correlation = &llm.CorrelationAssessment{
			Verdict: "verified", SeedEventID: lineage.SeedEventID, ParentEventID: lineage.ParentEventID,
			RelationType: lineage.RelationType, Relationship: lineage.Relationship,
			EvidenceEventIDs: append([]string(nil), lineage.EvidenceEventIDs...),
		}
		if m.claimTransform != nil {
			m.claimTransform(analysis.Correlation)
		}
	}
	return analysis, err
}

func (m *redactionRecordingModel) DecideActions(ctx context.Context, event llm.EventData, analysis *llm.Analysis, goals []llm.GoalData) (*llm.ActionPlan, error) {
	m.decided, m.goals = event, goals
	return m.assessmentVerdictModel.DecideActions(ctx, event, analysis, goals)
}

func (m *redactionRecordingModel) CheckGoalProgress(_ context.Context, progress *llm.ProgressState) (*llm.GoalStatus, error) {
	m.progress = progress
	return &llm.GoalStatus{}, nil
}

func TestInvestigationRedactsCompleteModelRequestWithoutChangingEvidence(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		name := "disabled"
		if enabled {
			name = "enabled"
		}
		t.Run(name, func(t *testing.T) {
			const relationship = "HOST-A shared specific artifact path c:/users/alice/secret.exe with seed seed"
			client := &scoreShadowForensicClient{
				events: map[string]mcpclient.Event{"child": {
					EventID: "child", Hostname: "HOST-A", ObjectType: "file", TimeKind: "UNTIMED",
					Title: "HOST-A contacted 192.0.2.8", Entity: `C:\Users\alice\secret.exe`,
				}},
				relatedResults: []mcpclient.Event{{
					EventID: "context", Hostname: "HOST-B", ObjectType: "file", TimeKind: "UNTIMED",
					Title: "HOST-A and HOST-B", Entity: "/home/alice/secret",
					Comments: []mcpclient.Comment{{Comment: relationship, Category: "human"}},
				}},
			}
			model := &redactionRecordingModel{assessmentVerdictModel: assessmentVerdictModel{
				analysis: &llm.Analysis{Summary: "Requires review", Severity: "medium", Disposition: "suspicious", Confidence: 0.9},
				plan:     &llm.ActionPlan{},
			}}
			engine := newScoreShadowTestEngine(client)
			engine.scenario.ScoreShadow = nil
			engine.llmClient = model
			engine.config = &agentconfig.Config{}
			engine.config.Safety.Redaction = agentconfig.RedactionConfig{
				StripHostnames: enabled, StripPaths: enabled, StripUsernames: enabled, StripIPs: enabled,
			}
			engine.state.Mission = "Review /home/alice/secret on HOST-A at 192.0.2.8"
			engine.scenario.Mission = engine.state.Mission
			engine.state.Goals = []Goal{{ID: "goal-1", Description: relationship, SuccessCriteria: "Review HOST-B at 192.0.2.8"}}
			todo := &TodoItem{ID: "todo", Type: "investigate", EventID: "child", SeedEventID: "seed", Relationship: relationship}
			if err := engine.investigateEvent(context.Background(), todo); err != nil {
				t.Fatal(err)
			}
			engine.thinkingLog.Add(PhaseAnalyzing, relationship, "")
			if err := engine.checkGoalProgress(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err := engine.parseMission(context.Background()); err != nil {
				t.Fatal(err)
			}
			payload, err := json.Marshal([]interface{}{model.analyzed, model.context, model.decided, model.goals, model.progress, model.mission})
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{"alice", "HOST-A", "HOST-B", "192.0.2.8"} {
				if strings.Contains(string(payload), secret) == enabled {
					t.Fatalf("redaction enabled=%v; unexpected presence of %q in %s", enabled, secret, payload)
				}
			}
			if model.decided.Investigation.SeedEventID != "seed" || model.goals[0].ID != "goal-1" {
				t.Fatal("redaction changed evidence or goal identifiers")
			}
			if todo.Relationship != relationship || engine.state.Goals[0].Description != relationship ||
				client.events["child"].Entity != `C:\Users\alice\secret.exe` ||
				engine.eventCache["child"].Entity != `C:\Users\alice\secret.exe` {
				t.Fatal("redaction modified stored evidence or engine-owned context")
			}
		})
	}
}

func TestScoreShadowRedactedClaimsRemainExactAndPreserveRawProof(t *testing.T) {
	for _, tamper := range []bool{false, true} {
		name := "exact model-visible proof"
		if tamper {
			name = "fabricated raw proof fails closed"
		}
		t.Run(name, func(t *testing.T) {
			const relationship = "shared specific artifact path c:/users/alice/secret.exe with seed seed"
			client := &scoreShadowForensicClient{events: map[string]mcpclient.Event{
				"child": {EventID: "child", Hostname: "HOST-A", ObjectType: "file", TimeKind: "UNTIMED"},
			}}
			model := &redactionRecordingModel{assessmentVerdictModel: assessmentVerdictModel{
				analysis: &llm.Analysis{Summary: "Requires review", Severity: "medium", Disposition: "suspicious", Confidence: 0.9},
				plan:     &llm.ActionPlan{Actions: []llm.Action{{Type: "tag", Value: "review"}, {Type: "comment", Value: "Verified relationship."}}},
			}}
			if tamper {
				model.claimTransform = func(claim *llm.CorrelationAssessment) {
					// If the gate redacts the claim too, both paths would collapse to
					// the same placeholder and this fabrication would pass.
					claim.Relationship = "shared specific artifact path c:/users/mallory/fabricated.exe with seed seed"
				}
			}
			engine := newScoreShadowTestEngine(client)
			engine.llmClient = model
			engine.config = &agentconfig.Config{}
			engine.config.Safety.Redaction.StripPaths = true
			todo := &TodoItem{
				ID: "todo", Type: "investigate", EventID: "child", SeedEventID: "seed", ParentEventID: "seed",
				Relationship: relationship, RelationType: scoreShadowRelationSameSourceLog,
				CandidateFamily: "discovery", EvidenceEventIDs: []string{"seed", "child"}, Depth: 1,
			}
			if err := engine.investigateEvent(context.Background(), todo); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(model.analyzed.Investigation.Relationship, "alice") {
				t.Fatalf("model received raw proof: %s", model.analyzed.Investigation.Relationship)
			}
			wantBundles := 1
			if tamper {
				wantBundles = 0
			}
			if len(client.bundleProvenance) != wantBundles {
				t.Fatalf("bundle count = %d, want %d", len(client.bundleProvenance), wantBundles)
			}
			if !tamper && client.bundleProvenance[0].Relationship != relationship {
				t.Fatalf("stored proof changed: %#v", client.bundleProvenance[0])
			}
		})
	}
}

func TestNormalizedWindowsUsernamesAreRedactedWithoutHidingPath(t *testing.T) {
	for _, path := range []string{`c:/users/alice/secret.exe`, `C:\Users\alice\secret.exe`} {
		got := redactString("shared path "+path, "", agentconfig.RedactionConfig{StripUsernames: true})
		if strings.Contains(got, "alice") || !strings.Contains(got, "secret.exe") || !strings.Contains(got, "[REDACTED_USER]") {
			t.Fatalf("username-only redaction = %q", got)
		}
	}
}

func TestDeterministicAdmissionRedactionKeepsRawAuthority(t *testing.T) {
	policy := discoveryGatePolicy()
	policy.Families[0].Queries[0].Text = "c:/users/alice/secret.exe"
	root := discoveryGateEvent("root", "registry-value")
	client := &discoveryGateMutationClient{events: map[string]mcpclient.Event{root.EventID: root}}
	model := discoveryGateModel()
	engine := newDeterministicDiscoveryTestEngine(client, model, policy)
	engine.config = &agentconfig.Config{}
	engine.config.Safety.Redaction.StripPaths = true
	if !engine.queueDeterministicDiscoveryRoot(root, policy.Families[0], policy.Families[0].Queries[0], -1000) {
		t.Fatal("root admission failed")
	}
	todo := engine.state.PopTodo()
	admission, ok := engine.discoveryAdmissionFor(root.EventID)
	if !ok || !strings.Contains(admission.Relationship, "alice") {
		t.Fatalf("missing raw admission proof: %#v", admission)
	}
	// The admission registry overrides these public todo fields. Redaction must
	// happen after that override and must never weaken registry authority.
	todo.Relationship = "model-supplied fake relationship"
	if err := engine.investigateEvent(context.Background(), todo); err != nil {
		t.Fatal(err)
	}
	if got := model.event.Investigation.Relationship; strings.Contains(got, "alice") || !strings.Contains(got, "[REDACTED_PATH]") {
		t.Fatalf("admission relationship was not redacted: %q", got)
	}
	if len(client.tagsAdded) != 1 || len(client.provenance) != 1 || client.provenance[0].Relationship != admission.Relationship {
		t.Fatalf("redaction changed admission authority or persisted proof: %#v", client.provenance)
	}
	stored, ok := engine.discoveryAdmissionFor(root.EventID)
	if !ok || stored.Relationship != admission.Relationship {
		t.Fatal("raw admission registry was modified")
	}
}
