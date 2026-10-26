package engine

import (
	"fmt"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

const discoveryRelationLiteralMatch = "discovery_literal_match"

// discoveryAdmission is an engine-owned capability: only an event in this
// registry may be annotated while deterministic discovery is active. Todo
// fields and model prose deliberately are not authority because both may be
// copied into follow-up work.
type discoveryAdmission struct {
	Root             bool
	Family           string
	SeedEventID      string
	ParentEventID    string
	Relationship     string
	RelationType     string
	EvidenceEventIDs []string
	Strength         int
}

func discoveryAdmissionKey(eventID string) string {
	return strings.ToLower(strings.TrimSpace(eventID))
}

func (e *Engine) discoveryAdmissionFor(eventID string) (discoveryAdmission, bool) {
	if e == nil || e.deterministicDiscoveryPolicy() == nil {
		return discoveryAdmission{}, false
	}
	admission, ok := e.discoveryAdmissions[discoveryAdmissionKey(eventID)]
	if !ok {
		return discoveryAdmission{}, false
	}
	admission.EvidenceEventIDs = append([]string(nil), admission.EvidenceEventIDs...)
	return admission, true
}

func (e *Engine) configuredDiscoveryFamily(familyID string) (scenario.DeterministicDiscoveryFamily, bool) {
	policy := e.deterministicDiscoveryPolicy()
	if policy == nil {
		return scenario.DeterministicDiscoveryFamily{}, false
	}
	for _, family := range policy.Families {
		if strings.EqualFold(strings.TrimSpace(family.ID), strings.TrimSpace(familyID)) {
			return family, true
		}
	}
	return scenario.DeterministicDiscoveryFamily{}, false
}

// queueDeterministicDiscoveryRoot is the only root admission path. The root
// must still match the configured family after hydration; a raw query result
// or a model-generated todo is insufficient.
func (e *Engine) queueDeterministicDiscoveryRoot(
	event mcpclient.Event,
	family scenario.DeterministicDiscoveryFamily,
	query scenario.DeterministicDiscoveryQuery,
	priority int,
) bool {
	if event.EventID == "" || e.deterministicDiscoveryPolicy() == nil || e.state == nil {
		return false
	}
	configured, ok := e.configuredDiscoveryFamily(family.ID)
	if !ok || !configuredDiscoveryQuery(configured, query) || !matchesDeterministicDiscoveryFamily(event, configured) {
		return false
	}
	queryText := strings.TrimSpace(query.Text)
	relationship := fmt.Sprintf("matched deterministic discovery family %s", configured.ID)
	if queryText != "" {
		relationship += fmt.Sprintf(" via literal query %q", queryText)
	}
	admission := discoveryAdmission{
		Root:             true,
		Family:           strings.TrimSpace(configured.ID),
		SeedEventID:      event.EventID,
		Relationship:     relationship,
		RelationType:     discoveryRelationLiteralMatch,
		EvidenceEventIDs: []string{event.EventID},
		Strength:         1000,
	}
	item := TodoItem{
		Type:        "investigate",
		Description: fmt.Sprintf("Assess discovered %s event: %s (score: %g)", configured.ID, event.Title, event.Score),
		Priority:    priority,
		Source:      "deterministic_discovery:" + configured.ID,
		EventID:     event.EventID,
		Lineage: Lineage{
			SeedEventID:      event.EventID,
			Relationship:     relationship,
			DiscoveryFamily:  admission.Family,
			RelationType:     admission.RelationType,
			EvidenceEventIDs: append([]string(nil), admission.EvidenceEventIDs...),
		},
	}
	if !e.addTodo(item) {
		return false
	}
	if e.discoveryAdmissions == nil {
		e.discoveryAdmissions = make(map[string]discoveryAdmission)
	}
	e.discoveryAdmissions[discoveryAdmissionKey(event.EventID)] = admission
	return true
}

func configuredDiscoveryQuery(family scenario.DeterministicDiscoveryFamily, query scenario.DeterministicDiscoveryQuery) bool {
	for _, configured := range family.Queries {
		if strings.TrimSpace(configured.Text) == strings.TrimSpace(query.Text) &&
			strings.EqualFold(strings.TrimSpace(configured.ObjectType), strings.TrimSpace(query.ObjectType)) {
			return true
		}
	}
	return false
}

// buildDeterministicDiscoveryDescendantAdmission proves both halves of the
// scope rule: the immediate parent is admitted and the child independently
// looks like a configured persistence family, while their forensic relation
// is concrete (never merely temporal, common, or asserted by the model).
func (e *Engine) buildDeterministicDiscoveryDescendantAdmission(
	parent, candidate *mcpclient.Event,
) (discoveryAdmission, bool) {
	if parent == nil || candidate == nil || candidate.EventID == "" || strings.EqualFold(parent.EventID, candidate.EventID) {
		return discoveryAdmission{}, false
	}
	parentAdmission, ok := e.discoveryAdmissionFor(parent.EventID)
	if !ok {
		return discoveryAdmission{}, false
	}
	family, ok := e.matchingDiscoveryFamily(*candidate, parentAdmission.Family)
	if !ok {
		return discoveryAdmission{}, false
	}
	proof := scoreShadowLineageProof{}
	if candidate.Direct && (sameCompositeEvidenceScope(parent, candidate) || len(candidate.MatchTypes) == 0 || hasExplicitReferenceMatch(candidate.MatchTypes)) {
		proof = scoreShadowLineageProof{
			SeedEventID:      parent.EventID,
			ParentEventID:    parent.EventID,
			RelationType:     scoreShadowRelationDirectReference,
			EvidenceEventIDs: canonicalEvidenceEventIDs(parent.EventID, candidate.EventID),
			Relationship:     fmt.Sprintf("direct/reference relationship to admitted parent event %s", parent.EventID),
			Verified:         true,
			Strength:         700,
		}
	} else {
		proof = buildScoreShadowLineageProof(
			parent,
			parent,
			candidate,
			scenario.ScoreShadowCandidateFamily{ID: family.ID},
		)
	}
	if !proof.Verified || !isVerifiedScoreShadowRelation(proof.RelationType) {
		return discoveryAdmission{}, false
	}
	return discoveryAdmission{
		Family:           strings.TrimSpace(family.ID),
		SeedEventID:      parentAdmission.SeedEventID,
		ParentEventID:    parent.EventID,
		Relationship:     proof.Relationship,
		RelationType:     proof.RelationType,
		EvidenceEventIDs: canonicalEvidenceEventIDs(parentAdmission.SeedEventID, parent.EventID, candidate.EventID),
		Strength:         proof.Strength,
	}, true
}

func (e *Engine) matchingDiscoveryFamily(event mcpclient.Event, preferredID string) (scenario.DeterministicDiscoveryFamily, bool) {
	policy := e.deterministicDiscoveryPolicy()
	if policy == nil {
		return scenario.DeterministicDiscoveryFamily{}, false
	}
	if preferred, ok := e.configuredDiscoveryFamily(preferredID); ok && matchesDeterministicDiscoveryFamily(event, preferred) {
		return preferred, true
	}
	for _, family := range policy.Families {
		if strings.EqualFold(strings.TrimSpace(family.ID), strings.TrimSpace(preferredID)) {
			continue
		}
		if matchesDeterministicDiscoveryFamily(event, family) {
			return family, true
		}
	}
	return scenario.DeterministicDiscoveryFamily{}, false
}

func matchesDeterministicDiscoveryFamily(event mcpclient.Event, family scenario.DeterministicDiscoveryFamily) bool {
	if len(family.ObjectTypes) > 0 && !containsFold(family.ObjectTypes, event.ObjectType) {
		return false
	}
	if len(family.Modules) > 0 && !containsFold(family.Modules, event.Module) {
		return false
	}
	text := normalizeDiscoveryText(strings.Join([]string{
		event.ObjectType,
		event.ObjectID,
		event.Title,
		event.Entity,
		event.Module,
		event.RecordKind,
		event.RawObject,
		event.RawReasons,
		event.RawReferences,
		event.RawRecord,
	}, "\n"))
	for _, term := range family.MatchTerms {
		if normalized := normalizeDiscoveryText(term); normalized != "" && strings.Contains(text, normalized) {
			return true
		}
	}
	return false
}

func containsFold(values []string, want string) bool {
	want = strings.TrimSpace(want)
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), want) {
			return true
		}
	}
	return false
}

func normalizeDiscoveryText(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	// Full event JSON escapes Windows separators while structured fields do not.
	// Collapse those representations so the configured literal remains stable.
	for strings.Contains(value, `\\`) {
		value = strings.ReplaceAll(value, `\\`, `\`)
	}
	return value
}

func (e *Engine) storeDiscoveryAdmission(eventID string, admission discoveryAdmission) {
	key := discoveryAdmissionKey(eventID)
	if key == "" {
		return
	}
	if e.discoveryAdmissions == nil {
		e.discoveryAdmissions = make(map[string]discoveryAdmission)
	}
	current, exists := e.discoveryAdmissions[key]
	if exists && (current.Root || current.Strength >= admission.Strength) {
		return
	}
	admission.EvidenceEventIDs = append([]string(nil), admission.EvidenceEventIDs...)
	e.discoveryAdmissions[key] = admission
}

func (e *Engine) discoveryAnnotationAllowed(event *mcpclient.Event) (discoveryAdmission, bool, string) {
	if e.deterministicDiscoveryPolicy() == nil {
		return discoveryAdmission{}, true, ""
	}
	if event == nil {
		return discoveryAdmission{}, false, "the event is unavailable"
	}
	admission, ok := e.discoveryAdmissionFor(event.EventID)
	if !ok {
		return discoveryAdmission{}, false, "the event was not admitted by deterministic discovery"
	}
	family, configured := e.configuredDiscoveryFamily(admission.Family)
	if !configured || !matchesDeterministicDiscoveryFamily(*event, family) {
		return discoveryAdmission{}, false, "the hydrated event does not match its configured persistence family"
	}
	if admission.Root {
		if admission.SeedEventID != event.EventID || admission.ParentEventID != "" ||
			admission.RelationType != discoveryRelationLiteralMatch {
			return discoveryAdmission{}, false, "the discovery root has invalid engine lineage"
		}
	} else if admission.SeedEventID == "" || admission.ParentEventID == "" ||
		!isVerifiedScoreShadowRelation(admission.RelationType) {
		return discoveryAdmission{}, false, "the related event lacks a concrete engine-verified lineage"
	}
	return admission, true, ""
}
