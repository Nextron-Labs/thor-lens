package engine

// Lineage is the branch an investigation todo belongs to: the root seed, the
// exact event that led to it and the engine-owned proof of their relation.
// TodoItem embeds it, so its fields encode flat in the todo's JSON.
type Lineage struct {
	SeedEventID      string   `json:"seed_event_id,omitempty"`      // Root high-score pivot for this branch
	ParentEventID    string   `json:"parent_event_id,omitempty"`    // Exact event that discovered this item
	Relationship     string   `json:"relationship,omitempty"`       // Why the child may be related to its parent/seed
	CandidateFamily  string   `json:"candidate_family,omitempty"`   // Independent score-shadow behavior/artifact budget
	DiscoveryFamily  string   `json:"discovery_family,omitempty"`   // Engine-admitted deterministic discovery family
	RelationType     string   `json:"relation_type,omitempty"`      // Engine-verified structured relationship class
	EvidenceEventIDs []string `json:"evidence_event_ids,omitempty"` // Exact evidence rows supporting the relationship
}
