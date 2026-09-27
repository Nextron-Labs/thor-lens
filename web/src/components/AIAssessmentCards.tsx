import { Badge, Box, Group, Stack, Text } from '@mantine/core';
import { IconRobot } from '@tabler/icons-react';
import type {
  AIAssessment,
  AnnotationProvenance,
  EventDetail,
  ThreatVerdict,
} from '../api/types';
import { formatUtcDateTime } from '../utils/eventTime';
import { EvidenceDisclosure } from './EvidenceDisclosure';
import './AIAssessmentCards.css';

interface AIAssessmentCardsProps {
  assessments: AIAssessment[];
  currentEventId: string;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
}

interface AssessmentConsensus {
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

const VERDICT_PRESENTATION: Record<ThreatVerdict, { label: string; color: string }> = {
  malicious: { label: 'Malicious', color: 'forensicRed' },
  suspicious: { label: 'Suspicious', color: 'forensicYellow' },
  benign: { label: 'Benign', color: 'forensicGreen' },
  unknown: { label: 'Unknown', color: 'gray' },
};

const VERDICT_ORDER: Record<ThreatVerdict, number> = {
  malicious: 0,
  suspicious: 1,
  unknown: 2,
  benign: 3,
};

const CONFIDENCE_RANK_PRESENTATION = {
  highest: { label: 'Highest confidence', color: 'forensicBlue' },
  'tied-highest': { label: 'Tied highest confidence', color: 'forensicYellow' },
  lower: { label: 'Lower confidence', color: 'gray' },
} as const;

function assessmentConfidencePercentage(confidence: number): number {
  return Math.round(normalizedAssessmentConfidence(confidence) * 100);
}

function normalizedAssessmentConfidence(confidence: number): number {
  if (!Number.isFinite(confidence)) return 0;
  return Math.max(0, Math.min(1, confidence <= 1 ? confidence : confidence / 100));
}

function assessmentTimestamp(assessment: AIAssessment): string {
  return assessment.assessed_at || assessment.updated_at || assessment.created_at || '';
}

function distinctiveRunSuffix(runID: string): string {
  const normalized = runID.trim();
  if (!normalized) return '—';
  if (normalized.length <= 14) return normalized;
  return `…${normalized.slice(-8)}`;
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

function groupAssessments(assessments: AIAssessment[]): AssessmentConsensus[] {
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
      assessmentConfidencePercentage(assessment.confidence)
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

function assessmentConfidenceRange(consensus: AssessmentConsensus): string {
  if (consensus.confidenceMin === consensus.confidenceMax) {
    return `${consensus.confidenceMin}% confidence`;
  }
  return `${consensus.confidenceMin}–${consensus.confidenceMax}% confidence`;
}

function assessmentProvenance(assessment: AIAssessment): AnnotationProvenance | undefined {
  if (
    !assessment.run_id
    && !assessment.scenario_id
    && !(assessment.evidence_event_ids?.length)
  ) {
    return undefined;
  }
  return {
    run_id: assessment.run_id || 'Unavailable',
    scenario_id: assessment.scenario_id || 'Unavailable',
    evidence_event_ids: assessment.evidence_event_ids,
  };
}

function AssessmentSource({
  assessment,
  currentEventId,
  onSelectEvent,
}: {
  assessment: AIAssessment;
  currentEventId: string;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
}) {
  const assessedAt = assessmentTimestamp(assessment);
  const model = [assessment.provider, assessment.model].filter(Boolean).join(' / ');
  const versionDetails = [
    assessment.scenario_version ? `scenario v${assessment.scenario_version}` : '',
    assessment.worker_version ? `worker v${assessment.worker_version}` : '',
    assessment.schema_version ? `schema v${assessment.schema_version}` : '',
  ].filter(Boolean);

  return (
    <Box className="ai-assessment-card-source">
      <Group gap={6} wrap="wrap">
        <Text size="xs" c="dimmed" ff="monospace">
          scenario {assessment.scenario_id || '—'}
        </Text>
        <Text
          size="xs"
          c="dimmed"
          ff="monospace"
          title={assessment.run_id || undefined}
        >
          run {assessment.run_id ? distinctiveRunSuffix(assessment.run_id) : '—'}
        </Text>
        {assessment.id !== undefined ? (
          <Text size="xs" c="dimmed" ff="monospace">
            assessment #{assessment.id}
          </Text>
        ) : null}
      </Group>
      {(model || versionDetails.length > 0 || assessedAt) ? (
        <Group gap="xs" mt={3} wrap="wrap">
          {model ? <Text size="xs" c="dimmed" ff="monospace">{model}</Text> : null}
          {versionDetails.map((detail) => (
            <Text key={detail} size="xs" c="dimmed" ff="monospace">{detail}</Text>
          ))}
          {assessedAt ? (
            <Text size="xs" c="dimmed" ff="monospace">
              {formatUtcDateTime(assessedAt)}
            </Text>
          ) : null}
        </Group>
      ) : null}
      <EvidenceDisclosure
        provenance={assessmentProvenance(assessment)}
        currentEventId={currentEventId}
        onSelectEvent={onSelectEvent}
      />
    </Box>
  );
}

function AssessmentCard({
  consensus,
  currentEventId,
  onSelectEvent,
}: {
  consensus: AssessmentConsensus;
  currentEventId: string;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
}) {
  const verdict = VERDICT_PRESENTATION[consensus.verdict] || VERDICT_PRESENTATION.unknown;
  const confidenceRank = CONFIDENCE_RANK_PRESENTATION[consensus.confidenceRank];
  const workerCount = new Set(consensus.assessments.map((assessment, index) => (
    assessment.run_id || `${assessment.scenario_id || 'assessment'}:${index}`
  ))).size;

  return (
    <Box className="ai-assessment-card" data-verdict={consensus.verdict}>
      <Group justify="space-between" gap="xs" mb={5} wrap="wrap">
        <Group gap={6} wrap="wrap">
          <IconRobot size={14} />
          <Text size="xs" fw={750} c="forensicBlue.3">
            AI Assessment
          </Text>
          <Badge size="xs" variant="outline" color="forensicBlue">
            {workerCount === 1 ? '1 worker' : `${workerCount} workers agree`}
          </Badge>
          <Badge size="xs" variant="light" color={confidenceRank.color}>
            {confidenceRank.label}
          </Badge>
        </Group>
        <Group gap={6}>
          <Badge size="xs" variant="light" color={verdict.color}>
            {verdict.label}
          </Badge>
          <Text size="xs" c="dimmed" ff="monospace">
            {assessmentConfidenceRange(consensus)}
          </Text>
        </Group>
      </Group>
      <Text size="sm" c="gray.1" style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>
        {consensus.representative.summary}
      </Text>
      {consensus.evidenceCount > 0 ? (
        <Text size="xs" c="dimmed" ff="monospace" mt={6}>
          {consensus.evidenceCount} evidence reference{consensus.evidenceCount === 1 ? '' : 's'}
        </Text>
      ) : null}
      <Stack className="ai-assessment-card-sources" gap={0} mt={6}>
        {consensus.assessments.map((assessment, index) => (
          <AssessmentSource
            key={`${assessment.scenario_id || 'assessment'}:${assessment.run_id || index}`}
            assessment={assessment}
            currentEventId={currentEventId}
            onSelectEvent={onSelectEvent}
          />
        ))}
      </Stack>
    </Box>
  );
}

export function AIAssessmentCards({
  assessments,
  currentEventId,
  onSelectEvent,
}: AIAssessmentCardsProps) {
  const groups = groupAssessments(assessments);
  if (groups.length === 0) return null;

  return (
    <Stack gap="xs">
      {groups.map((consensus) => (
        <AssessmentCard
          key={consensus.key}
          consensus={consensus}
          currentEventId={currentEventId}
          onSelectEvent={onSelectEvent}
        />
      ))}
    </Stack>
  );
}
