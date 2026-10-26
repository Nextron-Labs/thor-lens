// AI assessment confidence runs from 0 to 1: storage and the API reject any
// other value, so there is no percent scale to convert.

/** The confidence to compare and group by; a non-finite value counts as 0. */
export function normalizedAssessmentConfidence(confidence: number): number {
  if (!Number.isFinite(confidence)) return 0;
  return Math.max(0, Math.min(1, confidence));
}

/** The confidence as a whole percentage, as the cards and the copied text show it. */
export function assessmentConfidencePercent(confidence: number): number {
  return Math.round(normalizedAssessmentConfidence(confidence) * 100);
}
