package engine

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

const scoreShadowGateRelationship = "same source log access.log as seed seed; line distance 2"

// scoreShadowGateInput is one call of scoreShadowAnnotationBundleAllowed for
// the score-shadow child "child" of seed "seed" through parent "parent".
type scoreShadowGateInput struct {
	todo       *TodoItem
	event      *mcpclient.Event
	analysis   *llm.Analysis
	actionPlan *llm.ActionPlan
}

// newScoreShadowGateInput returns an input that passes every check of the
// gate: a medium-or-higher malicious assessment whose structured claim
// repeats the engine proof exactly, with tags, one comment and one bookmark.
func newScoreShadowGateInput() scoreShadowGateInput {
	todo := &TodoItem{ID: "todo", Type: "investigate", EventID: "child", Depth: 2}
	todo.SeedEventID, todo.ParentEventID = "seed", "parent"
	todo.Relationship, todo.RelationType = scoreShadowGateRelationship, scoreShadowRelationSameSourceLog
	todo.CandidateFamily, todo.EvidenceEventIDs = "anydesk", []string{"seed", "parent", "child"}
	return scoreShadowGateInput{
		todo:  todo,
		event: &mcpclient.Event{EventID: "child", Score: 0},
		analysis: &llm.Analysis{
			Summary: " AnyDesk was installed through the webshell ", Severity: " High ", Disposition: "malicious", Confidence: 0.9,
			Correlation: &llm.CorrelationAssessment{
				Verdict: "Verified", SeedEventID: "seed", ParentEventID: "parent",
				RelationType: scoreShadowRelationSameSourceLog, Relationship: "same source log  access.log as seed seed;\nline distance 2",
				EvidenceEventIDs: []string{"CHILD", "parent", "seed", "seed"},
			},
		},
		actionPlan: &llm.ActionPlan{Actions: []llm.Action{
			{Type: "tag", EventID: "child", Value: "rat"},
			{Type: "tag", EventID: "child", Value: "anydesk"},
			{Type: "tag", Value: "rat"},
			{Type: "comment", EventID: "child", Value: "AnyDesk was installed silently."},
			{Type: "bookmark", EventID: "child", Value: true},
		}},
	}
}

func TestScoreShadowGateBuildsTheBundleFromTheEngineProof(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	input := newScoreShadowGateInput()

	bundle, allowed, reason := engine.scoreShadowAnnotationBundleAllowed(input.todo, input.event, input.analysis, input.actionPlan)
	if !allowed || reason != "" {
		t.Fatalf("scoreShadowAnnotationBundleAllowed() = rejected %q, want the bundle", reason)
	}
	want := scoreShadowAnnotationBundle{
		tags:     []string{"anydesk", "rat"},
		comment:  "[AI agent] AnyDesk was installed silently.",
		bookmark: true,
		provenance: mcpclient.AnnotationProvenance{
			RunID: "run", ScenarioID: "score-shadow", SeedEventID: "seed", ParentEventID: "parent",
			Relationship: scoreShadowGateRelationship, RelationType: scoreShadowRelationSameSourceLog,
			EvidenceEventIDs: []string{"seed", "parent", "child"}, CandidateFamily: "anydesk",
			Severity: "high", Disposition: "malicious", GateVersion: scoreShadowGateVersion,
			Reason: "AnyDesk was installed through the webshell",
		},
	}
	if !reflect.DeepEqual(bundle, want) {
		t.Fatalf("bundle = %#v\nwant %#v", bundle, want)
	}

	t.Run("a child without a parent names its seed as parent", func(t *testing.T) {
		input := newScoreShadowGateInput()
		input.todo.ParentEventID, input.todo.Depth = "", 1
		input.todo.EvidenceEventIDs = []string{"seed", "child"}
		input.analysis.Correlation.ParentEventID = "seed"
		input.analysis.Correlation.EvidenceEventIDs = []string{"seed", "child"}

		bundle, allowed, reason := engine.scoreShadowAnnotationBundleAllowed(input.todo, input.event, input.analysis, input.actionPlan)
		if !allowed {
			t.Fatalf("scoreShadowAnnotationBundleAllowed() = rejected %q, want the bundle", reason)
		}
		if bundle.provenance.ParentEventID != "seed" || !reflect.DeepEqual(bundle.provenance.EvidenceEventIDs, []string{"seed", "child"}) {
			t.Fatalf("provenance = %#v, want the seed as parent and evidence seed, child", bundle.provenance)
		}
	})
}

func TestScoreShadowGateRejectionReasons(t *testing.T) {
	tests := []struct {
		name   string
		change func(engine *Engine, input *scoreShadowGateInput)
		want   string
	}{
		{
			name:   "no score-shadow policy",
			change: func(engine *Engine, _ *scoreShadowGateInput) { engine.scenario.ScoreShadow = nil },
			want:   "score-shadow annotation context is incomplete",
		},
		{
			name:   "no action plan",
			change: func(_ *Engine, input *scoreShadowGateInput) { input.actionPlan = nil },
			want:   "score-shadow annotation context is incomplete",
		},
		{
			name: "registered root seed",
			change: func(_ *Engine, input *scoreShadowGateInput) {
				input.todo = &TodoItem{ID: "todo", Type: "investigate", EventID: "seed"}
				input.todo.SeedEventID = "seed"
				input.event = &mcpclient.Event{EventID: "seed", Score: 80}
			},
			want: "root seeds use the normal annotation path",
		},
		{
			name: "routine conclusion",
			change: func(_ *Engine, input *scoreShadowGateInput) {
				input.analysis.Reasoning = "This is routine administrative activity."
			},
			want: "Analysis or action plan affirmatively concludes the activity is benign, routine, expected, or a false positive",
		},
		{
			name:   "no candidate family",
			change: func(_ *Engine, input *scoreShadowGateInput) { input.todo.CandidateFamily = " " },
			want:   "Score-shadow child has no deterministic candidate family",
		},
		{
			name: "unverified relation type",
			change: func(_ *Engine, input *scoreShadowGateInput) {
				input.todo.RelationType = scoreShadowRelationTemporal
				input.analysis.Correlation.RelationType = scoreShadowRelationTemporal
			},
			want: `Score-shadow child relation type "temporal_proximity" is not an engine-verified relation`,
		},
		{
			name:   "no relationship fact",
			change: func(_ *Engine, input *scoreShadowGateInput) { input.todo.Relationship = "" },
			want:   "Score-shadow child has no engine-owned relationship fact",
		},
		{
			name:   "no correlation claim",
			change: func(_ *Engine, input *scoreShadowGateInput) { input.analysis.Correlation = nil },
			want:   "Analysis has no structured correlation claim",
		},
		{
			name:   "unverified claim",
			change: func(_ *Engine, input *scoreShadowGateInput) { input.analysis.Correlation.Verdict = "plausible" },
			want:   `Analysis correlation verdict "plausible" is not verified`,
		},
		{
			name:   "claimed seed differs",
			change: func(_ *Engine, input *scoreShadowGateInput) { input.analysis.Correlation.SeedEventID = "other-seed" },
			want:   "Structured correlation seed_event_id does not exactly match the engine proof",
		},
		{
			name:   "claimed parent missing",
			change: func(_ *Engine, input *scoreShadowGateInput) { input.analysis.Correlation.ParentEventID = " " },
			want:   "Structured correlation parent_event_id does not exactly match the engine proof",
		},
		{
			name: "claimed relation type differs",
			change: func(_ *Engine, input *scoreShadowGateInput) {
				input.analysis.Correlation.RelationType = scoreShadowRelationSameObject
			},
			want: "Structured correlation relation_type does not exactly match the engine proof",
		},
		{
			name: "claimed relationship differs",
			change: func(_ *Engine, input *scoreShadowGateInput) {
				input.analysis.Correlation.Relationship = "same source log access.log as seed seed"
			},
			want: "Structured correlation relationship does not exactly match the engine proof",
		},
		{
			name: "claimed evidence incomplete",
			change: func(_ *Engine, input *scoreShadowGateInput) {
				input.analysis.Correlation.EvidenceEventIDs = []string{"seed", "child"}
			},
			want: "Structured correlation evidence_event_ids do not exactly match the engine-approved evidence set",
		},
		{
			name:   "todo evidence differs",
			change: func(_ *Engine, input *scoreShadowGateInput) { input.todo.EvidenceEventIDs = []string{"seed", "child"} },
			want:   "Structured correlation evidence_event_ids do not exactly match the engine-approved evidence set",
		},
		{
			name: "action for another event",
			change: func(_ *Engine, input *scoreShadowGateInput) {
				input.actionPlan.Actions[0].EventID = "seed"
			},
			want: `Invalid annotation proposal: action target "seed" differs from analyzed event "child"`,
		},
		{
			name: "comment over the length limit",
			change: func(_ *Engine, input *scoreShadowGateInput) {
				input.actionPlan.Actions[3].Value = strings.Repeat("x", maxCommentLength)
			},
			want: "Invalid annotation proposal: comment must be 1-2000 characters",
		},
		{
			name: "no tag",
			change: func(_ *Engine, input *scoreShadowGateInput) {
				input.actionPlan.Actions = input.actionPlan.Actions[3:]
			},
			want: "A verified score-shadow annotation requires at least one tag and exactly one non-empty comment",
		},
		{
			name: "two comments",
			change: func(_ *Engine, input *scoreShadowGateInput) {
				input.actionPlan.Actions = append(input.actionPlan.Actions, llm.Action{Type: "comment", Value: "Second comment."})
			},
			want: "A verified score-shadow annotation requires at least one tag and exactly one non-empty comment",
		},
		{
			name: "two bookmarks",
			change: func(_ *Engine, input *scoreShadowGateInput) {
				input.actionPlan.Actions = append(input.actionPlan.Actions, llm.Action{Type: "bookmark", Value: true})
			},
			want: "A score-shadow annotation may contain at most one bookmark proposal",
		},
		{
			name: "client without atomic bundles",
			change: func(engine *Engine, _ *scoreShadowGateInput) {
				engine.mcpClient = struct{ forensicClient }{&deterministicDiscoveryForensicClient{}}
			},
			want: "Forensic client does not support atomic score-shadow annotation bundles",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
			input := newScoreShadowGateInput()
			test.change(engine, &input)

			bundle, allowed, reason := engine.scoreShadowAnnotationBundleAllowed(input.todo, input.event, input.analysis, input.actionPlan)
			if allowed || reason != test.want {
				t.Fatalf("scoreShadowAnnotationBundleAllowed() = allowed %v, reason %q; want rejected with %q", allowed, reason, test.want)
			}
			if !reflect.DeepEqual(bundle, scoreShadowAnnotationBundle{}) {
				t.Fatalf("rejected bundle = %#v, want the zero bundle", bundle)
			}
		})
	}
}

// When several claim fields are wrong, the stored reason names the first one
// in lineage order: seed_event_id, parent_event_id, relation_type, then
// relationship. The same claim must always give the same reason.
func TestScoreShadowGateNamesTheFirstMismatchingClaimField(t *testing.T) {
	wrongClaim := map[string]func(claim *llm.CorrelationAssessment){
		"seed_event_id":   func(claim *llm.CorrelationAssessment) { claim.SeedEventID = "other-seed" },
		"parent_event_id": func(claim *llm.CorrelationAssessment) { claim.ParentEventID = "other-parent" },
		"relation_type":   func(claim *llm.CorrelationAssessment) { claim.RelationType = scoreShadowRelationSameObject },
		"relationship":    func(claim *llm.CorrelationAssessment) { claim.Relationship = "a relationship the engine never proved" },
	}
	tests := []struct {
		wrong []string
		want  string
	}{
		{wrong: []string{"relationship", "relation_type", "parent_event_id", "seed_event_id"}, want: "seed_event_id"},
		{wrong: []string{"relationship", "relation_type", "parent_event_id"}, want: "parent_event_id"},
		{wrong: []string{"relationship", "relation_type"}, want: "relation_type"},
	}
	for _, test := range tests {
		t.Run(strings.Join(test.wrong, ","), func(t *testing.T) {
			engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
			input := newScoreShadowGateInput()
			for _, field := range test.wrong {
				wrongClaim[field](input.analysis.Correlation)
			}
			want := "Structured correlation " + test.want + " does not exactly match the engine proof"

			reasons := make(map[string]int)
			for range 200 {
				_, _, reason := engine.scoreShadowAnnotationBundleAllowed(input.todo, input.event, input.analysis, input.actionPlan)
				reasons[reason]++
			}
			if len(reasons) != 1 || reasons[want] != 200 {
				t.Fatalf("200 identical calls gave the reasons %v, want %q every time", reasons, want)
			}
		})
	}
}

// The bundle gate runs only for an assessment that analysisMutationAllowed
// already accepted: investigateEvent drops every proposed action of an
// assessment below the confidence, severity or verdict threshold first.
func TestScoreShadowChildMutationThresholdsApplyBeforeTheBundleGate(t *testing.T) {
	tests := []struct {
		name        string
		severity    string
		disposition string
		confidence  float64
		claim       string
		wantSummary string
		wantDetails string
	}{
		{
			name: "confidence", severity: "high", disposition: "malicious", confidence: 0.6, claim: "seed",
			wantSummary: "Annotations skipped", wantDetails: "Analysis confidence 0.60 is below the 0.70 mutation threshold",
		},
		{
			name: "severity", severity: "low", disposition: "malicious", confidence: 0.9, claim: "seed",
			wantSummary: "Annotations skipped", wantDetails: `Analysis severity "low" is below the required medium level`,
		},
		{
			name: "verdict", severity: "high", disposition: "Unknown", confidence: 0.9, claim: "seed",
			wantSummary: "Annotations skipped", wantDetails: `Analysis verdict "unknown" does not permit annotations`,
		},
		{
			name: "thresholds met", severity: "high", disposition: "malicious", confidence: 0.9, claim: "other-seed",
			wantSummary: "Score-shadow annotations skipped",
			wantDetails: "Structured correlation seed_event_id does not exactly match the engine proof",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			event := mcpclient.Event{EventID: "child", ObjectType: "process", Title: "candidate", Score: 0, TimeKind: "UNTIMED", TsPrecision: "none"}
			client := &scoreShadowForensicClient{events: map[string]mcpclient.Event{"child": event}}
			input := newScoreShadowGateInput()
			input.analysis.Severity, input.analysis.Disposition, input.analysis.Confidence = test.severity, test.disposition, test.confidence
			input.analysis.Correlation.SeedEventID = test.claim
			engine := newScoreShadowTestEngine(client)
			engine.llmClient = &lineageRecordingLLM{analysis: input.analysis, actionPlan: input.actionPlan}

			if err := engine.investigateEvent(context.Background(), input.todo); err != nil {
				t.Fatalf("investigateEvent() error = %v", err)
			}
			if len(client.bundleProvenance) != 0 || len(client.tagsAdded) != 0 || len(client.commentsAdded) != 0 {
				t.Fatalf("annotations written: bundles %d, tags %v, comments %v", len(client.bundleProvenance), client.tagsAdded, client.commentsAdded)
			}
			var skips []string
			for _, entry := range engine.thinkingLog.GetAll() {
				if entry.Summary == "Annotations skipped" || entry.Summary == "Score-shadow annotations skipped" {
					skips = append(skips, entry.Summary+": "+entry.Details)
				}
			}
			if want := []string{test.wantSummary + ": " + test.wantDetails}; !reflect.DeepEqual(skips, want) {
				t.Fatalf("annotation skips = %q, want %q", skips, want)
			}
		})
	}
}
