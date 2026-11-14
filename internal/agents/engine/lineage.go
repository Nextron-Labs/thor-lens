package engine

import (
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// modelHypothesisPrefix marks a stored relationship that a model wrote.
const modelHypothesisPrefix = "Model hypothesis (unverified): "

// Lineage is the branch an investigation todo belongs to: the root seed, the
// exact event that led to it and the engine-owned proof of their relation.
// When ModelWritten is set, Relationship is instead the reason a model gave
// for the follow-up that found the event, which the engine never checked.
// TodoItem embeds it, so its fields encode flat in the todo's JSON.
type Lineage struct {
	SeedEventID      string   `json:"seed_event_id,omitempty"`      // Root high-score pivot for this branch
	ParentEventID    string   `json:"parent_event_id,omitempty"`    // Exact event that discovered this item
	Relationship     string   `json:"relationship,omitempty"`       // Why the child may be related to its parent/seed
	CandidateFamily  string   `json:"candidate_family,omitempty"`   // Independent score-shadow behavior/artifact budget
	DiscoveryFamily  string   `json:"discovery_family,omitempty"`   // Engine-admitted deterministic discovery family
	RelationType     string   `json:"relation_type,omitempty"`      // Engine-verified structured relationship class
	EvidenceEventIDs []string `json:"evidence_event_ids,omitempty"` // Exact evidence rows supporting the relationship
	ModelWritten     bool     `json:"model_written,omitempty"`      // Relationship is a model's unverified hypothesis
}

// clone returns the lineage with its own copy of the evidence IDs.
func (l Lineage) clone() Lineage {
	l.EvidenceEventIDs = append([]string(nil), l.EvidenceEventIDs...)
	return l
}

// replacedBy returns the lineage with every non-empty field of next in place
// of its own.
func (l Lineage) replacedBy(next Lineage) Lineage {
	if next.SeedEventID != "" {
		l.SeedEventID = next.SeedEventID
	}
	if next.ParentEventID != "" {
		l.ParentEventID = next.ParentEventID
	}
	if next.Relationship != "" {
		l.Relationship = next.Relationship
		l.ModelWritten = next.ModelWritten
	}
	if next.CandidateFamily != "" {
		l.CandidateFamily = next.CandidateFamily
	}
	if next.DiscoveryFamily != "" {
		l.DiscoveryFamily = next.DiscoveryFamily
	}
	if next.RelationType != "" {
		l.RelationType = next.RelationType
	}
	if len(next.EvidenceEventIDs) > 0 {
		l.EvidenceEventIDs = append([]string(nil), next.EvidenceEventIDs...)
	}
	return l
}

// applyTo puts the lineage into the investigation context the model sees. A
// model-written relationship goes there as a hypothesis, never as the
// engine's relationship.
func (l Lineage) applyTo(investigation *llm.InvestigationContext) {
	investigation.SeedEventID = l.SeedEventID
	investigation.ParentEventID = l.ParentEventID
	investigation.Relationship = l.Relationship
	if l.ModelWritten {
		investigation.Relationship, investigation.ModelHypothesis = "", l.Relationship
	}
	investigation.CandidateFamily = l.CandidateFamily
	investigation.DiscoveryFamily = l.DiscoveryFamily
	investigation.RelationType = l.RelationType
	investigation.EvidenceEventIDs = append([]string(nil), l.EvidenceEventIDs...)
}

// provenance binds an annotation to the run and the branch that produced
// it. Provenance records one family: the candidate family, or the discovery
// family when the branch has none. A model-written relationship is stored
// marked as a model hypothesis.
func (l Lineage) provenance(runID, scenarioID string) mcpclient.AnnotationProvenance {
	family := l.CandidateFamily
	if family == "" {
		family = l.DiscoveryFamily
	}
	relationship := l.Relationship
	if l.ModelWritten && relationship != "" {
		relationship = modelHypothesisPrefix + relationship
	}
	return mcpclient.AnnotationProvenance{
		RunID:            runID,
		ScenarioID:       scenarioID,
		SeedEventID:      l.SeedEventID,
		ParentEventID:    l.ParentEventID,
		Relationship:     relationship,
		RelationType:     l.RelationType,
		EvidenceEventIDs: append([]string(nil), l.EvidenceEventIDs...),
		CandidateFamily:  family,
	}
}

// lineage is the branch a deterministic discovery admission gives its event.
func (a discoveryAdmission) lineage() Lineage {
	return Lineage{
		SeedEventID:      a.SeedEventID,
		ParentEventID:    a.ParentEventID,
		Relationship:     a.Relationship,
		DiscoveryFamily:  a.Family,
		RelationType:     a.RelationType,
		EvidenceEventIDs: append([]string(nil), a.EvidenceEventIDs...),
	}
}

// lineage is the branch a score-shadow proof gives a dynamically found child.
// The child carries the dynamic candidate family only for a verified relation.
func (p scoreShadowLineageProof) lineage() Lineage {
	return Lineage{
		SeedEventID:      p.SeedEventID,
		ParentEventID:    p.ParentEventID,
		Relationship:     p.Relationship,
		CandidateFamily:  scoreShadowDynamicCandidateFamily(p.RelationType),
		RelationType:     p.RelationType,
		EvidenceEventIDs: append([]string(nil), p.EvidenceEventIDs...),
	}
}

// harvestLineage is the branch a candidate harvest gives a candidate of
// family. The proof relates the candidate to its seed directly, so the seed
// is both its seed and its parent.
func (p scoreShadowLineageProof) harvestLineage(family string) Lineage {
	return Lineage{
		SeedEventID:      p.SeedEventID,
		ParentEventID:    p.ParentEventID,
		Relationship:     p.Relationship,
		CandidateFamily:  family,
		RelationType:     p.RelationType,
		EvidenceEventIDs: append([]string(nil), p.EvidenceEventIDs...),
	}
}

// scoreShadowChildLineage is the lineage of a query result or context event
// found from parentTodo while score-shadow is active: the engine's structured
// proof of its relation to the branch, or the inherited lineage when no proof
// can be built. A child must earn its candidate family from that proof; a
// configured family never passes to an unverified child merely because its
// parent had one. The proof does not decide the discovery family.
func (e *Engine) scoreShadowChildLineage(parentTodo *TodoItem, parent, candidate *mcpclient.Event, inherited Lineage) Lineage {
	inherited.CandidateFamily = ""
	proof := e.scoreShadowProofForCandidate(parentTodo, parent, candidate)
	if proof.Relationship == "" {
		return inherited
	}
	lineage := proof.lineage()
	lineage.DiscoveryFamily = inherited.DiscoveryFamily
	return lineage
}
