import { Badge, Box, Group, Stack, Text } from '@mantine/core';
import { IconRobot } from '@tabler/icons-react';
import type {
  AIAssessment,
  AnnotationProvenance,
  EventDetail,
  ThreatVerdict,
} from '../api/types';
import {
  assessmentConfidenceRange,
  assessmentTimestamp,
  groupAssessments,
  type AssessmentConsensus,
} from '../utils/assessmentConsensus';
import { formatUtcDateTime } from '../utils/eventTime';
import { EvidenceDisclosure } from './EvidenceDisclosure';
import './AIAssessmentCards.css';

interface AIAssessmentCardsProps {
  assessments: AIAssessment[];
  currentEventId: string;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
}

const VERDICT_PRESENTATION: Record<ThreatVerdict, { label: string; color: string }> = {
  malicious: { label: 'Malicious', color: 'forensicRed' },
  suspicious: { label: 'Suspicious', color: 'forensicYellow' },
  benign: { label: 'Benign', color: 'forensicGreen' },
  unknown: { label: 'Unknown', color: 'gray' },
};

const CONFIDENCE_RANK_PRESENTATION = {
  highest: { label: 'Highest confidence', color: 'forensicBlue' },
  'tied-highest': { label: 'Tied highest confidence', color: 'forensicYellow' },
  lower: { label: 'Lower confidence', color: 'gray' },
} as const;

function distinctiveRunSuffix(runID: string): string {
  const normalized = runID.trim();
  if (!normalized) return '—';
  if (normalized.length <= 14) return normalized;
  return `…${normalized.slice(-8)}`;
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
