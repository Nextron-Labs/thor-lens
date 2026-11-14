import type { AnnotationProvenance, Comment } from '../api/types';

const AI_COMMENT_PREFIX = '[AI agent] ';
const SCORE_SHADOW_GATE_VERSION = 'score-shadow-v1';

export type EvidenceRole = 'seed' | 'parent' | 'evidence';

export interface EvidenceReference {
  eventId: string;
  roles: EvidenceRole[];
}

function normalizedEventId(eventId: string): string {
  return eventId.trim().toLowerCase();
}

export function getEvidenceReferences(
  provenance: AnnotationProvenance | undefined,
  currentEventId: string,
): EvidenceReference[] {
  if (!provenance) return [];

  const currentId = normalizedEventId(currentEventId);
  const references: EvidenceReference[] = [];
  const referenceById = new Map<string, EvidenceReference>();

  const addReference = (eventId: string | undefined, role: EvidenceRole) => {
    const trimmedId = eventId?.trim();
    if (!trimmedId) return;

    const key = normalizedEventId(trimmedId);
    if (key === currentId) return;

    const existing = referenceById.get(key);
    if (existing) {
      if (role === 'evidence') return;
      existing.roles = existing.roles.filter((existingRole) => existingRole !== 'evidence');
      if (!existing.roles.includes(role)) existing.roles.push(role);
      return;
    }

    const reference = { eventId: trimmedId, roles: [role] };
    referenceById.set(key, reference);
    references.push(reference);
  };

  addReference(provenance.seed_event_id, 'seed');
  addReference(provenance.parent_event_id, 'parent');
  for (const eventId of provenance.evidence_event_ids || []) {
    addReference(eventId, 'evidence');
  }

  return references;
}

function legacyScoreShadowPrefix(provenance: AnnotationProvenance): string | null {
  if (
    provenance.gate_version !== SCORE_SHADOW_GATE_VERSION
    || !provenance.seed_event_id
    || !provenance.parent_event_id
    || !provenance.relation_type
    || !provenance.evidence_event_ids?.length
  ) {
    return null;
  }

  return `Correlated with seed ${provenance.seed_event_id} via ${provenance.relation_type}; parent ${provenance.parent_event_id}; evidence ${provenance.evidence_event_ids.join(', ')}.`;
}

function replaceKnownProvenanceTokens(
  text: string,
  provenance: AnnotationProvenance | undefined,
  currentEventId: string,
): string {
  if (!provenance) return text;

  const labelsById = new Map<string, string>();
  const addLabel = (eventId: string | undefined, label: string) => {
    const trimmedId = eventId?.trim();
    if (trimmedId && !labelsById.has(trimmedId)) labelsById.set(trimmedId, label);
  };

  addLabel(currentEventId, 'this event');
  addLabel(provenance.seed_event_id, 'the related event');
  if (provenance.parent_event_id !== provenance.seed_event_id) {
    addLabel(provenance.parent_event_id, 'the preceding related event');
  }
  for (const eventId of provenance.evidence_event_ids || []) {
    if (
      eventId !== currentEventId
      && eventId !== provenance.seed_event_id
      && eventId !== provenance.parent_event_id
    ) {
      addLabel(eventId, 'a supporting event');
    }
  }

  let presented = text;
  const knownIds = [...labelsById.entries()].sort(([left], [right]) => right.length - left.length);
  for (const [eventId, label] of knownIds) {
    presented = presented.split(eventId).join(label);
  }
  if (provenance.relation_type) {
    presented = presented
      .split(provenance.relation_type)
      .join(humanizeRelationType(provenance.relation_type));
  }
  return presented;
}

function stripLegacyModelLead(text: string): string {
  const legacyLeads = [
    'Score-shadow child verified against seed the related event:',
    'Score-shadow child verified against the related event:',
  ];
  for (const lead of legacyLeads) {
    if (text.slice(0, lead.length).toLowerCase() === lead.toLowerCase()) {
      const remainder = text.slice(lead.length).trimStart();
      return /^[a-z]/.test(remainder)
        ? remainder[0].toUpperCase() + remainder.slice(1)
        : remainder;
    }
  }
  return text;
}

function humanizeRelationType(relationType: string): string {
  return relationType.trim().replace(/_+/g, ' ');
}

export function getProvenanceRelationshipText(
  provenance: AnnotationProvenance,
  currentEventId: string,
): string {
  const relationship = provenance.relationship?.trim()
    || (provenance.relation_type ? humanizeRelationType(provenance.relation_type) : '');
  return replaceKnownProvenanceTokens(relationship, provenance, currentEventId);
}

// The engine stores a relationship that a model wrote with this prefix
// (modelHypothesisPrefix in internal/agents/engine/lineage.go).
const MODEL_HYPOTHESIS_PREFIX = 'Model hypothesis (unverified): ';

// How the audit trail labels the relationship text of a provenance: a model's
// hypothesis, an engine-verified relation, or, without a relation type, a
// relation the engine never verified. Older workers stored model-written text
// without the prefix, so such text reads as not verified.
export function labelProvenanceRelationship(
  provenance: AnnotationProvenance,
  text: string,
): { label: string; text: string } {
  if (text.startsWith(MODEL_HYPOTHESIS_PREFIX)) {
    return { label: 'Model hypothesis (unverified)', text: text.slice(MODEL_HYPOTHESIS_PREFIX.length) };
  }
  return { label: provenance.relation_type ? 'Relationship' : 'Relationship (not verified)', text };
}

export function getCommentDisplayText(comment: Comment): string {
  let text = comment.comment.startsWith(AI_COMMENT_PREFIX)
    ? comment.comment.slice(AI_COMMENT_PREFIX.length).trimStart()
    : comment.comment;

  if (comment.provenance) {
    const legacyPrefix = legacyScoreShadowPrefix(comment.provenance);
    if (legacyPrefix && text.startsWith(legacyPrefix)) {
      text = text.slice(legacyPrefix.length).trimStart();
    }
  }

  text = replaceKnownProvenanceTokens(text, comment.provenance, comment.event_id);
  if (comment.provenance?.gate_version === SCORE_SHADOW_GATE_VERSION) {
    text = stripLegacyModelLead(text);
  }
  return text;
}
