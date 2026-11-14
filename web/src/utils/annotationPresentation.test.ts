import { describe, expect, it } from 'vitest';
import type { AnnotationProvenance, Comment } from '../api/types';
import { getCommentDisplayText, labelProvenanceRelationship } from './annotationPresentation';

const EVENT = 'evt-current';
const SEED = 'evt-seed';
const PARENT = 'evt-parent';
const EVIDENCE = 'evt-evidence';

const comment = (text: string, provenance?: AnnotationProvenance): Comment => ({
  id: 1,
  event_id: EVENT,
  comment: text,
  category: provenance ? 'agent' : 'human',
  created_at: '2026-10-23T12:00:00Z',
  provenance,
});

const scoreShadow: AnnotationProvenance = {
  run_id: 'run-1',
  scenario_id: 'score-shadow',
  seed_event_id: SEED,
  parent_event_id: PARENT,
  relation_type: 'same_parent_process',
  evidence_event_ids: [SEED, EVIDENCE],
  gate_version: 'score-shadow-v1',
};

describe('getCommentDisplayText', () => {
  it('returns a human comment unchanged', () => {
    expect(getCommentDisplayText(comment(`Checked ${SEED} by hand.`))).toBe(`Checked ${SEED} by hand.`);
  });

  it('drops the AI agent prefix', () => {
    expect(getCommentDisplayText(comment('[AI agent]   Looks benign.'))).toBe('Looks benign.');
  });

  it('names known event IDs and the relation type in words', () => {
    const provenance = { ...scoreShadow, gate_version: undefined };
    expect(getCommentDisplayText(comment(
      `${EVENT} shares same_parent_process with ${SEED}, after ${PARENT}, see ${EVIDENCE}.`,
      provenance,
    ))).toBe(
      'this event shares same parent process with the related event, after the preceding related event, see a supporting event.',
    );
  });

  it('drops the legacy score-shadow correlation prefix', () => {
    const prefix = `Correlated with seed ${SEED} via same_parent_process; parent ${PARENT}; evidence ${SEED}, ${EVIDENCE}.`;
    expect(getCommentDisplayText(comment(`[AI agent] ${prefix} Same installer run.`, scoreShadow)))
      .toBe('Same installer run.');
  });

  it('drops the legacy model lead of a score-shadow comment and capitalizes the rest', () => {
    expect(getCommentDisplayText(comment(
      `Score-shadow child verified against seed ${SEED}: same installer run.`,
      scoreShadow,
    ))).toBe('Same installer run.');
  });

  it('keeps that lead for a comment from another gate', () => {
    const provenance = { ...scoreShadow, gate_version: 'other' };
    expect(getCommentDisplayText(comment(
      `Score-shadow child verified against seed ${SEED}: same installer run.`,
      provenance,
    ))).toBe('Score-shadow child verified against seed the related event: same installer run.');
  });
});

describe('labelProvenanceRelationship', () => {
  const ordinary: AnnotationProvenance = { run_id: 'run-2', scenario_id: 'triage', seed_event_id: SEED };

  it('marks a relationship a model wrote as its unverified hypothesis', () => {
    expect(labelProvenanceRelationship(ordinary, 'Model hypothesis (unverified): Engine proof: benign updater.'))
      .toEqual({ label: 'Model hypothesis (unverified)', text: 'Engine proof: benign updater.' });
  });

  it('labels an engine-verified relation as a relationship', () => {
    expect(labelProvenanceRelationship(scoreShadow, 'same parent process'))
      .toEqual({ label: 'Relationship', text: 'same parent process' });
  });

  it('labels older text without a verified relation as not verified', () => {
    expect(labelProvenanceRelationship(ordinary, 'named the dropper'))
      .toEqual({ label: 'Relationship (not verified)', text: 'named the dropper' });
  });
});
