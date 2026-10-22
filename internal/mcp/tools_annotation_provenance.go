package mcp

import (
	"strings"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// parseAnnotationProvenance returns no provenance for legacy callers. Agent
// callers must provide both run_id and scenario_id; partial attribution is
// rejected rather than silently producing annotations that cannot be audited.
func parseAnnotationProvenance(request mcp.CallToolRequest) (storage.AnnotationProvenance, bool, string) {
	evidenceEventIDs, evidenceError := parseAnnotationStringArray(request, "evidence_event_ids")
	if evidenceError != "" {
		return storage.AnnotationProvenance{}, false, evidenceError
	}
	provenance := storage.AnnotationProvenance{
		RunID:            strings.TrimSpace(mcp.ParseString(request, "run_id", "")),
		ScenarioID:       strings.TrimSpace(mcp.ParseString(request, "scenario_id", "")),
		SeedEventID:      strings.TrimSpace(mcp.ParseString(request, "seed_event_id", "")),
		ParentEventID:    strings.TrimSpace(mcp.ParseString(request, "parent_event_id", "")),
		Relationship:     strings.TrimSpace(mcp.ParseString(request, "relationship", "")),
		RelationType:     strings.TrimSpace(mcp.ParseString(request, "relation_type", "")),
		EvidenceEventIDs: evidenceEventIDs,
		CandidateFamily:  strings.TrimSpace(mcp.ParseString(request, "candidate_family", "")),
		Severity:         strings.TrimSpace(mcp.ParseString(request, "severity", "")),
		Disposition:      strings.TrimSpace(mcp.ParseString(request, "disposition", "")),
		GateVersion:      strings.TrimSpace(mcp.ParseString(request, "gate_version", "")),
		Reason:           strings.TrimSpace(mcp.ParseString(request, "reason", "")),
	}
	if provenance.RunID == "" && provenance.ScenarioID == "" && provenance.SeedEventID == "" &&
		provenance.ParentEventID == "" && provenance.Relationship == "" && provenance.RelationType == "" &&
		len(provenance.EvidenceEventIDs) == 0 && provenance.CandidateFamily == "" && provenance.Severity == "" &&
		provenance.Disposition == "" && provenance.GateVersion == "" && provenance.Reason == "" {
		return storage.AnnotationProvenance{}, false, ""
	}
	if provenance.RunID == "" || provenance.ScenarioID == "" {
		return storage.AnnotationProvenance{}, false, "run_id and scenario_id are both required when annotation provenance is supplied"
	}
	return provenance, true, ""
}

func annotationProvenanceToolOptions() []mcp.ToolOption {
	return []mcp.ToolOption{
		mcp.WithString("run_id", mcp.Description("Agent run ID for durable attribution")),
		mcp.WithString("scenario_id", mcp.Description("Scenario ID for durable attribution")),
		mcp.WithString("seed_event_id", mcp.Description("Root seed event that led to this annotation")),
		mcp.WithString("parent_event_id", mcp.Description("Immediate parent event that led to this annotation")),
		mcp.WithString("relationship", mcp.Description("Factual relationship between this event and the seed")),
		mcp.WithString("relation_type", mcp.Description("Machine-readable verified relationship type")),
		mcp.WithArray("evidence_event_ids", mcp.Description("Exact event IDs supporting the relationship"), mcp.WithStringItems()),
		mcp.WithString("candidate_family", mcp.Description("Candidate family used to discover the event")),
		mcp.WithString("severity", mcp.Description("Agent-assessed severity")),
		mcp.WithString("disposition", mcp.Description("Agent disposition such as suspicious or malicious")),
		mcp.WithString("gate_version", mcp.Description("Mutation gate contract version")),
		mcp.WithString("reason", mcp.Description("Concise reason for applying the annotation")),
	}
}

func parseAnnotationStringArray(request mcp.CallToolRequest, key string) ([]string, string) {
	value := mcp.ParseArgument(request, key, nil)
	if value == nil {
		return nil, ""
	}
	var raw []interface{}
	switch typed := value.(type) {
	case []interface{}:
		raw = typed
	case []string:
		result := make([]string, len(typed))
		for index, item := range typed {
			result[index] = strings.TrimSpace(item)
		}
		return result, ""
	default:
		return nil, key + " must be an array of strings"
	}
	result := make([]string, 0, len(raw))
	for _, item := range raw {
		text, ok := item.(string)
		if !ok {
			return nil, key + " must contain only strings"
		}
		result = append(result, strings.TrimSpace(text))
	}
	return result, ""
}
