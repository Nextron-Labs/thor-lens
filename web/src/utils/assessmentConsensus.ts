import type { AIAssessment, ThreatVerdict } from '../api/types';
import {
  assessmentConfidencePercent,
  normalizedAssessmentConfidence,
} from './assessmentConfidence';

export interface AssessmentConsensus {
  key: string;
  verdict: ThreatVerdict;
  assessments: AIAssessment[];
  representative: AIAssessment;
  confidenceMin: number;
  confidenceMax: number;
  normalizedConfidenceMax: number;
  evidenceCount: number;
  confidenceRank: 'highest' | 'tied-highest' | 'lower';
}

const VERDICT_ORDER: Record<ThreatVerdict, number> = {
  malicious: 0,
  suspicious: 1,
  unknown: 2,
  benign: 3,
};

export function assessmentTimestamp(assessment: AIAssessment): string {
  return assessment.assessed_at || assessment.created_at || '';
}

function compareAssessmentSources(left: AIAssessment, right: AIAssessment): number {
  const confidenceComparison = normalizedAssessmentConfidence(right.confidence)
    - normalizedAssessmentConfidence(left.confidence);
  if (confidenceComparison !== 0) return confidenceComparison;
  const timestampComparison = assessmentTimestamp(right).localeCompare(assessmentTimestamp(left));
  if (timestampComparison !== 0) return timestampComparison;
  const scenarioComparison = (left.scenario_id || '').localeCompare(right.scenario_id || '');
  if (scenarioComparison !== 0) return scenarioComparison;
  return (left.run_id || '').localeCompare(right.run_id || '');
}

export function groupAssessments(assessments: AIAssessment[]): AssessmentConsensus[] {
  const grouped = new Map<string, AIAssessment[]>();
  for (const assessment of assessments) {
    const decisive = normalizedAssessmentConfidence(assessment.confidence) >= 0.7;
    const key = `${assessment.verdict}:${decisive ? 'decisive' : 'review'}`;
    const current = grouped.get(key);
    if (current) {
      current.push(assessment);
    } else {
      grouped.set(key, [assessment]);
    }
  }

  const groups = Array.from(grouped.entries()).map(([key, members]) => {
    const sorted = [...members].sort(compareAssessmentSources);
    const confidences = sorted.map((assessment) => (
      assessmentConfidencePercent(assessment.confidence)
    ));
    const evidenceIDs = new Set(sorted.flatMap((assessment) => assessment.evidence_event_ids || []));
    return {
      key,
      verdict: sorted[0].verdict,
      assessments: sorted,
      representative: sorted[0],
      confidenceMin: Math.min(...confidences),
      confidenceMax: Math.max(...confidences),
      normalizedConfidenceMax: Math.max(
        ...sorted.map((assessment) => normalizedAssessmentConfidence(assessment.confidence)),
      ),
      evidenceCount: evidenceIDs.size,
      confidenceRank: 'lower' as const,
    };
  }).sort((left, right) => {
    const confidenceComparison = right.normalizedConfidenceMax - left.normalizedConfidenceMax;
    if (confidenceComparison !== 0) return confidenceComparison;
    const timestampComparison = assessmentTimestamp(right.representative)
      .localeCompare(assessmentTimestamp(left.representative));
    if (timestampComparison !== 0) return timestampComparison;
    const verdictComparison = VERDICT_ORDER[left.verdict] - VERDICT_ORDER[right.verdict];
    if (verdictComparison !== 0) return verdictComparison;
    return left.key.localeCompare(right.key);
  });

  if (groups.length === 0) return groups;
  const highestConfidence = groups[0].normalizedConfidenceMax;
  const highestCount = groups.filter(
    (group) => group.normalizedConfidenceMax === highestConfidence,
  ).length;
  return groups.map((group) => ({
    ...group,
    confidenceRank: group.normalizedConfidenceMax !== highestConfidence
      ? 'lower'
      : highestCount === 1 ? 'highest' : 'tied-highest',
  }));
}

export function assessmentConfidenceRange(consensus: AssessmentConsensus): string {
  if (consensus.confidenceMin === consensus.confidenceMax) {
    return `${consensus.confidenceMin}% confidence`;
  }
  return `${consensus.confidenceMin}–${consensus.confidenceMax}% confidence`;
}

// The conclusions the cards lead with: one, or those tied for the highest
// confidence. The others are lower-confidence disagreement.
export function leadingConclusions(groups: AssessmentConsensus[]): AssessmentConsensus[] {
  return groups.filter((group) => group.confidenceRank !== 'lower');
}

// What Overview's Copy text says of the leading conclusions.
export function verdictSummaryLines(assessments: AIAssessment[]): string[] {
  return leadingConclusions(groupAssessments(assessments)).flatMap((consensus) => [
    `AI verdict: ${consensus.verdict}, ${assessmentConfidenceRange(consensus)}`,
    `AI summary: ${consensus.representative.summary}`,
  ]);
}
