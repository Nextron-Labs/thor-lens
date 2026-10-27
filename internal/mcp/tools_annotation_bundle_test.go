package mcp

import (
	"context"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

func TestApplyAgentAnnotationBundleToolPersistsAtomicStructuredAnnotations(t *testing.T) {
	handler := newContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 10})
	if err != nil || len(result.Events) < 2 {
		t.Fatalf("GetEvents() = %#v, err = %v; want two fixture events", result, err)
	}
	childEventID := result.Events[0].EventID
	seedEventID := result.Events[1].EventID

	toolResult, err := handler.handleApplyAgentAnnotationBundle(context.Background(), callArgs(map[string]any{
		"event_id":           childEventID,
		"tags":               []any{"correlated", "needs-review"},
		"comment":            "Same source log activity links this child to the seed.",
		"bookmark":           true,
		"bookmark_label":     "Score shadow",
		"run_id":             "run-1",
		"scenario_id":        "score-shadow-correlation",
		"seed_event_id":      seedEventID,
		"parent_event_id":    seedEventID,
		"relationship":       "same source log and web-shell endpoint",
		"relation_type":      "same_source_log",
		"evidence_event_ids": []any{childEventID, seedEventID, seedEventID},
		"candidate_family":   "apache-webshell",
		"severity":           "high",
		"disposition":        "suspicious",
		"gate_version":       storage.AnnotationGateScoreShadowV1,
		"reason":             "Verified correlated activity",
	}))
	var response struct {
		Success      bool                         `json:"success"`
		EventID      string                       `json:"event_id"`
		CommentAdded bool                         `json:"comment_added"`
		Bookmarked   bool                         `json:"bookmarked"`
		Provenance   storage.AnnotationProvenance `json:"provenance"`
	}
	decodeToolResult(t, mustCall(t, toolResult, err), &response)
	if !response.Success || response.EventID != childEventID || !response.CommentAdded || !response.Bookmarked {
		t.Fatalf("bundle response = %#v", response)
	}
	if response.Provenance.ParentEventID != seedEventID || response.Provenance.RelationType != "same_source_log" {
		t.Fatalf("response provenance = %#v", response.Provenance)
	}

	tags, err := handler.annotations.GetTags(childEventID)
	if err != nil || len(tags) != 2 {
		t.Fatalf("tags = %#v, err = %v", tags, err)
	}
	comments, err := handler.annotations.GetComments(childEventID)
	if err != nil || len(comments) != 1 {
		t.Fatalf("comments = %#v, err = %v", comments, err)
	}
	annotations, err := handler.annotations.GetEventAnnotations(childEventID)
	if err != nil || len(annotations.Bookmarks) != 1 {
		t.Fatalf("annotations = %#v, err = %v; want one bookmark", annotations, err)
	}
	records, err := handler.annotations.GetAnnotationProvenance(storage.AnnotationProvenanceFilter{EventID: childEventID})
	if err != nil || len(records) != 4 {
		t.Fatalf("provenance = %#v, err = %v", records, err)
	}
	for _, record := range records {
		if record.Provenance.GateVersion != storage.AnnotationGateScoreShadowV1 ||
			record.Provenance.CandidateFamily != "apache-webshell" || len(record.Provenance.EvidenceEventIDs) != 2 {
			t.Fatalf("record provenance = %#v", record.Provenance)
		}
	}
}

func TestApplyAgentAnnotationBundleToolRejectsMissingOrUnsafeProvenance(t *testing.T) {
	handler := newContractHandler(t)
	result, err := handler.query.GetEvents(storage.EventsFilter{Limit: 10})
	if err != nil || len(result.Events) < 2 {
		t.Fatalf("GetEvents() = %#v, err = %v; want two fixture events", result, err)
	}
	childEventID := result.Events[0].EventID
	seedEventID := result.Events[1].EventID

	base := map[string]any{
		"event_id":           childEventID,
		"tags":               []any{"correlated"},
		"comment":            "Factual relationship comment",
		"run_id":             "run-1",
		"scenario_id":        "score-shadow-correlation",
		"seed_event_id":      seedEventID,
		"parent_event_id":    seedEventID,
		"relationship":       "same source log",
		"relation_type":      "same_source_log",
		"evidence_event_ids": []any{childEventID, seedEventID},
		"candidate_family":   "apache-webshell",
		"severity":           "medium",
		"disposition":        "suspicious",
		"gate_version":       storage.AnnotationGateScoreShadowV1,
		"reason":             "Verified relationship",
	}

	tests := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{name: "missing provenance", mutate: func(args map[string]any) {
			for _, key := range []string{"run_id", "scenario_id", "seed_event_id", "parent_event_id", "relationship", "relation_type", "evidence_event_ids", "candidate_family", "severity", "disposition", "gate_version", "reason"} {
				delete(args, key)
			}
		}},
		{name: "routine disposition", mutate: func(args map[string]any) { args["disposition"] = "routine" }},
		{name: "temporal relation", mutate: func(args map[string]any) { args["relation_type"] = "temporal_only" }},
		{name: "non-string tag", mutate: func(args map[string]any) { args["tags"] = []any{"correlated", 7} }},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := make(map[string]any, len(base))
			for key, value := range base {
				args[key] = value
			}
			test.mutate(args)
			toolResult, err := handler.handleApplyAgentAnnotationBundle(context.Background(), callArgs(args))
			toolResult = mustCall(t, toolResult, err)
			if !toolResult.IsError {
				t.Fatalf("unsafe bundle returned success: %#v", toolResult.Content)
			}
		})
	}

	records, err := handler.annotations.GetAnnotationProvenance(storage.AnnotationProvenanceFilter{EventID: childEventID})
	if err != nil || len(records) != 0 {
		t.Fatalf("rejected bundles wrote provenance: %#v, err = %v", records, err)
	}
}
