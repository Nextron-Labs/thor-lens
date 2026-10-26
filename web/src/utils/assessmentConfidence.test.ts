import { describe, expect, it } from 'vitest';
import { assessmentConfidencePercent, normalizedAssessmentConfidence } from './assessmentConfidence';

describe('assessment confidence', () => {
  it.each([
    [0, 0, 0],
    [0.004, 0.004, 0],
    [0.7, 0.7, 70],
    [0.85, 0.85, 85],
    [1, 1, 100],
  ])('reads %s as %s, %s %%', (confidence, normalized, percent) => {
    expect(normalizedAssessmentConfidence(confidence)).toBe(normalized);
    expect(assessmentConfidencePercent(confidence)).toBe(percent);
  });

  // Storage rejects these; the views still show no value below 0 or above 100 %.
  it.each([
    [-0.2, 0],
    [1.5, 100],
    [85, 100],
    [Number.NaN, 0],
    [Number.POSITIVE_INFINITY, 0],
  ])('keeps the out-of-range value %s at %s %%', (confidence, percent) => {
    expect(assessmentConfidencePercent(confidence)).toBe(percent);
  });
});
