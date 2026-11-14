package mcp

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/mark3labs/mcp-go/mcp"
)

// Limits of the provenance fields, in bytes of UTF-8 after surrounding blanks
// are trimmed. The built-in workers stay far below them: across the 18,322
// provenance records of five cases they annotated, the longest run, scenario,
// event ID, relation type or candidate family took 24 bytes, the longest
// relationship 212 and the longest reason 1,768, and no record named more
// than 3 evidence events. Without limits, one multi-megabyte reason made every
// bounded read of its event fail.
const (
	maxProvenanceIDBytes     = 128
	maxProvenanceTextBytes   = 8192
	maxProvenanceEvidenceIDs = MaxBulkItems
)

// parseAnnotationProvenance returns no provenance for legacy callers. Agent
// callers must provide both run_id and scenario_id; partial attribution is
// rejected rather than silently producing annotations that cannot be audited.
// Every field is trimmed and must keep within the limits above. The run must
// be registered and running, and the request must carry its token (see
// verifyRunProvenance).
func (h *Handler) parseAnnotationProvenance(request mcp.CallToolRequest) (storage.AnnotationProvenance, bool, *mcp.CallToolResult) {
	evidenceEventIDs, errResult := parseStrictStringArray(request, "evidence_event_ids")
	if errResult != nil {
		return storage.AnnotationProvenance{}, false, errResult
	}
	if len(evidenceEventIDs) > maxProvenanceEvidenceIDs {
		return storage.AnnotationProvenance{}, false, toolError(
			fmt.Sprintf("evidence_event_ids names %d events; the limit is %d", len(evidenceEventIDs), maxProvenanceEvidenceIDs),
			map[string]interface{}{"argument": "evidence_event_ids", "max_items": maxProvenanceEvidenceIDs})
	}
	for index := range evidenceEventIDs {
		argument := fmt.Sprintf("evidence_event_ids[%d]", index)
		if evidenceEventIDs[index], errResult = normalizeProvenanceID(argument, evidenceEventIDs[index]); errResult != nil {
			return storage.AnnotationProvenance{}, false, errResult
		}
		if evidenceEventIDs[index] == "" {
			return storage.AnnotationProvenance{}, false, toolError(argument+" is empty", map[string]interface{}{"argument": "evidence_event_ids"})
		}
	}
	// The calls run in the order of the fields; the first refusal is reported.
	id := func(argument string) string {
		value := ""
		if errResult == nil {
			value, errResult = normalizeProvenanceID(argument, mcp.ParseString(request, argument, ""))
		}
		return value
	}
	text := func(argument string) string {
		value := ""
		if errResult == nil {
			value, errResult = normalizeTextArgument(argument, mcp.ParseString(request, argument, ""), boundedProvenanceText(argument))
		}
		return value
	}
	provenance := storage.AnnotationProvenance{
		RunID:            id("run_id"),
		ScenarioID:       id("scenario_id"),
		SeedEventID:      id("seed_event_id"),
		ParentEventID:    id("parent_event_id"),
		Relationship:     text("relationship"),
		RelationType:     id("relation_type"),
		EvidenceEventIDs: evidenceEventIDs,
		CandidateFamily:  id("candidate_family"),
		Severity:         id("severity"),
		Disposition:      id("disposition"),
		GateVersion:      id("gate_version"),
		Reason:           text("reason"),
	}
	if errResult != nil {
		return storage.AnnotationProvenance{}, false, errResult
	}
	if provenance.RunID == "" && provenance.ScenarioID == "" && provenance.SeedEventID == "" &&
		provenance.ParentEventID == "" && provenance.Relationship == "" && provenance.RelationType == "" &&
		len(provenance.EvidenceEventIDs) == 0 && provenance.CandidateFamily == "" && provenance.Severity == "" &&
		provenance.Disposition == "" && provenance.GateVersion == "" && provenance.Reason == "" {
		return storage.AnnotationProvenance{}, false, nil
	}
	if provenance.RunID == "" || provenance.ScenarioID == "" {
		return storage.AnnotationProvenance{}, false, toolError("run_id and scenario_id are both required when annotation provenance is supplied")
	}
	if errResult := h.verifyRunProvenance(request, provenance.RunID, provenance.ScenarioID); errResult != nil {
		return storage.AnnotationProvenance{}, false, errResult
	}
	return provenance, true, nil
}

// normalizeProvenanceID trims an identifier or machine-readable provenance
// value and allows at most maxProvenanceIDBytes bytes of printable characters
// (unicode.IsPrint: letters, marks, digits, punctuation, symbols and the ASCII
// space), so none carries a control, format or line-break character. The set
// is wider than a slug because scenario and candidate-family IDs come from
// scenario files, which do not restrict them. An empty value is allowed.
func normalizeProvenanceID(argument, value string) (string, *mcp.CallToolResult) {
	value, errResult := normalizeTextArgument(argument, value, func(value string) (string, error) {
		value = strings.TrimSpace(value)
		if len(value) > maxProvenanceIDBytes {
			return "", &storage.InputLimitError{Input: argument, Bytes: len(value), MaxBytes: maxProvenanceIDBytes}
		}
		return value, nil
	})
	if errResult != nil {
		return "", errResult
	}
	if index := strings.IndexFunc(value, func(r rune) bool { return !unicode.IsPrint(r) }); index >= 0 {
		return "", toolError(
			fmt.Sprintf("%s contains the character %U, which is not printable; identifiers take letters, digits, punctuation, symbols and spaces", argument, []rune(value[index:])[0]),
			map[string]interface{}{"argument": argument})
	}
	return value, nil
}

// boundedProvenanceText is the rule of the relationship and reason text: at
// most maxProvenanceTextBytes bytes after trimming, empty allowed.
func boundedProvenanceText(argument string) func(string) (string, error) {
	return func(value string) (string, error) {
		value = strings.TrimSpace(value)
		if len(value) > maxProvenanceTextBytes {
			return "", &storage.InputLimitError{Input: argument, Bytes: len(value), MaxBytes: maxProvenanceTextBytes}
		}
		return value, nil
	}
}

func annotationProvenanceToolOptions() []mcp.ToolOption {
	return []mcp.ToolOption{
		mcp.WithString("run_id", mcp.Description("Agent run ID for durable attribution: a run registered with begin_agent_run whose token this request carries")),
		mcp.WithString("scenario_id", mcp.Description("Scenario ID for durable attribution, as registered with begin_agent_run")),
		mcp.WithString("seed_event_id", mcp.Description("Root seed event that led to this annotation")),
		mcp.WithString("parent_event_id", mcp.Description("Immediate parent event that led to this annotation")),
		mcp.WithString("relationship", mcp.Description("Factual relationship between this event and the seed (at most 8192 bytes)")),
		mcp.WithString("relation_type", mcp.Description("Machine-readable verified relationship type")),
		mcp.WithArray("evidence_event_ids", mcp.Description("Exact event IDs supporting the relationship (at most 100)"), mcp.WithStringItems()),
		mcp.WithString("candidate_family", mcp.Description("Candidate family used to discover the event")),
		mcp.WithString("severity", mcp.Description("Agent-assessed severity")),
		mcp.WithString("disposition", mcp.Description("Agent disposition such as suspicious or malicious")),
		mcp.WithString("gate_version", mcp.Description("Mutation gate contract version")),
		mcp.WithString("reason", mcp.Description("Concise reason for applying the annotation (at most 8192 bytes)")),
	}
}
