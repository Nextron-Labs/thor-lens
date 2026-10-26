import type { AnnotationCategory, CaseAnnotationType, CaseEvent, Comment } from '../api/types';

export type CaseTypeFilter = 'all' | CaseAnnotationType;

export interface CaseCommentPartition {
  // The comments the type and author filters show.
  visible: Comment[];
  // The comments a case card shows in full.
  expanded: Comment[];
  // The agent comments it folds into its earlier AI notes.
  earlierAgentNotes: Comment[];
}

// How a case card shows the comments of its event. The comments view shows
// every visible comment in full. Otherwise, next to structured assessments,
// the card shows the human comments in full, leaves an agent comment of an
// assessed run to the assessment cards and folds the other agent comments
// into earlier notes.
export function partitionCaseComments(
  event: CaseEvent,
  typeFilter: CaseTypeFilter,
  categories: AnnotationCategory[],
): CaseCommentPartition {
  const visible = typeFilter === 'all' || typeFilter === 'comment'
    ? (event.comments || []).filter((comment) => categories.includes(comment.category))
    : [];
  const assessments = event.ai_assessments || [];
  if (typeFilter === 'comment' || assessments.length === 0) {
    return { visible, expanded: visible, earlierAgentNotes: [] };
  }

  const assessedRuns = new Set(assessments
    .filter((assessment) => Boolean(assessment.run_id))
    .map((assessment) => `${assessment.event_id}\u0000${assessment.run_id}`));
  const assessed = (comment: Comment) => Boolean(comment.provenance?.run_id)
    && assessedRuns.has(`${comment.event_id}\u0000${comment.provenance?.run_id}`);
  return {
    visible,
    expanded: visible.filter((comment) => comment.category === 'human'),
    earlierAgentNotes: visible.filter((comment) => comment.category === 'agent' && !assessed(comment)),
  };
}
