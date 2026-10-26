import { describe, expect, it } from 'vitest';
import type { AIAssessment, AnnotationCategory, CaseEvent, Comment } from '../api/types';
import { partitionCaseComments, type CaseTypeFilter } from './caseComments';

const EVENT_ID = '00000000000000a1';

let nextId = 1;
function comment(text: string, category: AnnotationCategory, runId?: string, eventId = EVENT_ID): Comment {
  return {
    id: nextId++,
    event_id: eventId,
    comment: text,
    category,
    created_at: '2024-03-05T09:00:00Z',
    ...(runId ? { provenance: { run_id: runId, scenario_id: 'triage' } } : {}),
  };
}

function assessment(runId: string | undefined, eventId = EVENT_ID): AIAssessment {
  return {
    event_id: eventId,
    ...(runId ? { run_id: runId } : {}),
    verdict: 'suspicious',
    confidence: 0.7,
    summary: 'Suspicious',
  };
}

function caseEvent(comments: Comment[], assessments?: AIAssessment[]): CaseEvent {
  return {
    event_id: EVENT_ID,
    object_id: 'object-1',
    ts: '2024-03-01T12:00:00Z',
    ts_precision: 'second',
    object_type: 'file',
    time_kind: 'MODIFIED',
    title: 'Event',
    entity: 'C:\\Temp\\a.exe',
    score: 60,
    comments,
    ...(assessments ? { ai_assessments: assessments } : {}),
  };
}

const BOTH: AnnotationCategory[] = ['human', 'agent'];

// The comment texts of each part.
function parts(event: CaseEvent, typeFilter: CaseTypeFilter, categories = BOTH) {
  const { visible, expanded, earlierAgentNotes } = partitionCaseComments(event, typeFilter, categories);
  const texts = (comments: Comment[]) => comments.map((shown) => shown.comment);
  return { visible: texts(visible), expanded: texts(expanded), earlierAgentNotes: texts(earlierAgentNotes) };
}

const HUMAN = comment('human note', 'human');
const AGENT = comment('agent note', 'agent');
const RUN_1 = comment('agent note of run 1', 'agent', 'run-1');
const RUN_2 = comment('agent note of run 2', 'agent', 'run-2');

describe('partitionCaseComments', () => {
  it('shows every visible comment in full without structured assessments', () => {
    const event = caseEvent([HUMAN, AGENT, RUN_1]);
    for (const typeFilter of ['all', 'comment'] as const) {
      expect(parts(event, typeFilter), typeFilter).toEqual({
        visible: ['human note', 'agent note', 'agent note of run 1'],
        expanded: ['human note', 'agent note', 'agent note of run 1'],
        earlierAgentNotes: [],
      });
    }
    expect(parts(caseEvent([HUMAN], []), 'all')).toEqual({
      visible: ['human note'],
      expanded: ['human note'],
      earlierAgentNotes: [],
    });
  });

  it('leaves the comments of an assessed run to the assessments and folds the other agent comments', () => {
    expect(parts(caseEvent([RUN_1, HUMAN, RUN_2, AGENT], [assessment('run-1')]), 'all')).toEqual({
      visible: ['agent note of run 1', 'human note', 'agent note of run 2', 'agent note'],
      expanded: ['human note'],
      earlierAgentNotes: ['agent note of run 2', 'agent note'],
    });
  });

  it.each([
    ['without a run', assessment(undefined)],
    ['of another event', assessment('run-1', '00000000000000b2')],
  ])('folds the comment of a run whose assessment is %s', (_, other) => {
    expect(parts(caseEvent([HUMAN, RUN_1], [other]), 'all')).toEqual({
      visible: ['human note', 'agent note of run 1'],
      expanded: ['human note'],
      earlierAgentNotes: ['agent note of run 1'],
    });
  });

  it('shows every visible comment in full in the comments view', () => {
    expect(parts(caseEvent([RUN_1, HUMAN, AGENT], [assessment('run-1')]), 'comment')).toEqual({
      visible: ['agent note of run 1', 'human note', 'agent note'],
      expanded: ['agent note of run 1', 'human note', 'agent note'],
      earlierAgentNotes: [],
    });
  });

  it.each<CaseTypeFilter>(['assessment', 'tag', 'bookmark'])('shows no comment in the %s view', (typeFilter) => {
    expect(parts(caseEvent([HUMAN, RUN_1], [assessment('run-1')]), typeFilter)).toEqual({
      visible: [],
      expanded: [],
      earlierAgentNotes: [],
    });
  });

  it('shows the comments of the chosen authors only', () => {
    const event = caseEvent([RUN_1, HUMAN, AGENT], [assessment('run-1')]);
    expect(parts(event, 'all', ['human'])).toEqual({
      visible: ['human note'],
      expanded: ['human note'],
      earlierAgentNotes: [],
    });
    expect(parts(event, 'all', ['agent'])).toEqual({
      visible: ['agent note of run 1', 'agent note'],
      expanded: [],
      earlierAgentNotes: ['agent note'],
    });
    expect(parts(event, 'comment', [])).toEqual({ visible: [], expanded: [], earlierAgentNotes: [] });
  });

  it('reads an event without comments', () => {
    const event = caseEvent([], [assessment('run-1')]);
    delete event.comments;
    expect(parts(event, 'all')).toEqual({ visible: [], expanded: [], earlierAgentNotes: [] });
  });
});
