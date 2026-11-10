import type { CaseConfirmation, CaseDecision, CaseDecisionState, CaseDispositionReason } from '../api/types';

// The verdicts an analyst can confirm, and the reasons to dismiss an event, in
// the order the Case view and the inspector offer them.
export const CASE_CONFIRMATIONS: Array<{ value: CaseConfirmation; label: string }> = [
  { value: 'malicious', label: 'malicious' },
  { value: 'suspicious', label: 'suspicious' },
];

export const CASE_DISMISSAL_REASONS: Array<{ value: CaseDispositionReason; label: string }> = [
  { value: 'not_relevant', label: 'Not relevant' },
  { value: 'incorrect_ai_interpretation', label: 'Incorrect AI interpretation' },
  { value: 'false_positive', label: 'False positive' },
  { value: 'benign_expected', label: 'Benign / expected' },
  { value: 'duplicate', label: 'Duplicate' },
  { value: 'out_of_scope', label: 'Out of scope' },
  { value: 'other', label: 'Other' },
];

// The decision an event currently carries; a withdrawn one is none.
export function currentCaseDecision(state: CaseDecisionState | undefined): CaseDecision | undefined {
  if (!state || state.disposition === 'active') return undefined;
  return state.disposition === 'confirmed'
    ? { disposition: 'confirmed', reason: state.reason, note: state.note }
    : { disposition: 'dismissed', reason: state.reason, note: state.note };
}

// "Confirmed malicious" or "Dismissed · False positive", as the exports say.
export function caseDecisionLabel(decision: CaseDecision): string {
  if (decision.disposition === 'confirmed') {
    const verdict = CASE_CONFIRMATIONS.find((item) => item.value === decision.reason)?.label || decision.reason;
    return `Confirmed ${verdict}`;
  }
  const reason = CASE_DISMISSAL_REASONS.find((item) => item.value === decision.reason)?.label;
  return reason ? `Dismissed · ${reason}` : 'Dismissed';
}

export function sameCaseDecision(left: CaseDecision | undefined, right: CaseDecision | undefined): boolean {
  return left?.disposition === right?.disposition && left?.reason === right?.reason;
}
