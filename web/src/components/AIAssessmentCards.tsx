import { Badge, Box, Button, Group, Stack, Text } from '@mantine/core';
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
  leadingConclusions,
  type AssessmentConsensus,
} from '../utils/assessmentConsensus';
import { formatUtcDateTime } from '../utils/eventTime';
import { EvidenceDisclosure } from './EvidenceDisclosure';
import './AIAssessmentCards.css';

interface AIAssessmentCardsProps {
  assessments: AIAssessment[];
  currentEventId: string;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
  // Show each card's sources (scenario, run, model, versions and evidence)
  // behind a Details disclosure.
  collapseProvenance?: boolean;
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

// The workers behind assessments: one per run. An assessment without a run
// counts as a worker of its own.
function workerCount(assessments: AIAssessment[]): number {
  return new Set(assessments.map((assessment, index) => (
    assessment.run_id || `${assessment.scenario_id || 'assessment'}:${index}`
  ))).size;
}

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
  ranked,
  collapseProvenance,
  currentEventId,
  onSelectEvent,
}: {
  consensus: AssessmentConsensus;
  // Show the confidence rank among the other cards.
  ranked: boolean;
  collapseProvenance: boolean;
  currentEventId: string;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
}) {
  const verdict = VERDICT_PRESENTATION[consensus.verdict] || VERDICT_PRESENTATION.unknown;
  const confidenceRank = CONFIDENCE_RANK_PRESENTATION[consensus.confidenceRank];
  const workers = workerCount(consensus.assessments);
  const evidenceReferences = consensus.evidenceCount > 0
    ? `${consensus.evidenceCount} evidence reference${consensus.evidenceCount === 1 ? '' : 's'}`
    : '';
  const sources = (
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
  );

  return (
    <Box className="ai-assessment-card" data-verdict={consensus.verdict}>
      <Group justify="space-between" gap="xs" mb={5} wrap="wrap">
        <Group gap={6} wrap="wrap">
          <IconRobot size={14} />
          <Text size="xs" fw={750} c="forensicBlue.3">
            AI Assessment
          </Text>
          <Badge size="xs" variant="outline" color="forensicBlue">
            {workers === 1 ? '1 worker' : `${workers} workers agree`}
          </Badge>
          {ranked ? (
            <Badge size="xs" variant="light" color={confidenceRank.color}>
              {confidenceRank.label}
            </Badge>
          ) : null}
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
      {collapseProvenance ? (
        <details className="ai-assessment-card-details">
          <summary>{evidenceReferences ? `Details · ${evidenceReferences}` : 'Details'}</summary>
          {sources}
        </details>
      ) : (
        <>
          {evidenceReferences ? (
            <Text size="xs" c="dimmed" ff="monospace" mt={6}>
              {evidenceReferences}
            </Text>
          ) : null}
          {sources}
        </>
      )}
    </Box>
  );
}

// The leading AI conclusion in one badge, for a compact Case row.
export function AIVerdictBadge({
  assessments,
  className,
}: {
  assessments: AIAssessment[];
  className?: string;
}) {
  const leading = leadingConclusions(groupAssessments(assessments));
  if (leading.length === 0) return null;
  // Conclusions tied for the highest confidence differ in their verdict.
  const verdict = leading.length === 1
    ? VERDICT_PRESENTATION[leading[0].verdict] || VERDICT_PRESENTATION.unknown
    : { label: 'Conflicting', color: CONFIDENCE_RANK_PRESENTATION['tied-highest'].color };
  return (
    <Badge
      className={className}
      size="sm"
      variant="light"
      color={verdict.color}
      leftSection={<IconRobot size={11} />}
      title={leading.map((consensus) => consensus.representative.summary).join('\n\n')}
    >
      {leading.length === 1
        ? `${verdict.label} ${assessmentConfidenceRange(leading[0]).replace(' confidence', '')}`
        : verdict.label}
    </Badge>
  );
}

// The Assessments tab's leading card in short, for the inspector's Overview.
export function AIVerdictSummary({
  assessments,
  onShowAssessments,
}: {
  assessments: AIAssessment[];
  onShowAssessments: () => void;
}) {
  const groups = groupAssessments(assessments);
  const leading = leadingConclusions(groups);
  if (leading.length === 0) return null;
  const others = groups.length - leading.length;

  return (
    <Box
      className="ai-assessment-card"
      data-verdict={leading.length === 1 ? leading[0].verdict : undefined}
    >
      <Group justify="space-between" gap="xs" wrap="nowrap">
        <Group gap={6} wrap="wrap">
          <IconRobot size={14} />
          <Text size="xs" fw={750} c="forensicBlue.3">
            AI verdict
          </Text>
          {leading.length > 1 ? (
            <Badge size="xs" variant="light" color={CONFIDENCE_RANK_PRESENTATION['tied-highest'].color}>
              {CONFIDENCE_RANK_PRESENTATION['tied-highest'].label}
            </Badge>
          ) : null}
        </Group>
        <Button
          size="compact-xs"
          variant="subtle"
          color="forensicBlue"
          onClick={onShowAssessments}
          style={{ flexShrink: 0 }}
        >
          View Assessments
        </Button>
      </Group>
      <Stack gap={6} mt={4}>
        {leading.map((consensus) => {
          const verdict = VERDICT_PRESENTATION[consensus.verdict] || VERDICT_PRESENTATION.unknown;
          return (
            <Box key={consensus.key}>
              <Group gap={6} mb={2}>
                <Badge size="xs" variant="light" color={verdict.color}>
                  {verdict.label}
                </Badge>
                <Text size="xs" c="dimmed" ff="monospace">
                  {assessmentConfidenceRange(consensus)}
                </Text>
              </Group>
              <Text
                size="xs"
                c="gray.1"
                lineClamp={3}
                title={consensus.representative.summary}
                style={{ overflowWrap: 'anywhere' }}
              >
                {consensus.representative.summary}
              </Text>
            </Box>
          );
        })}
      </Stack>
      {others > 0 ? (
        <Text size="xs" c="dimmed" mt={4}>
          {others} more conclusion{others === 1 ? '' : 's'} at lower confidence
        </Text>
      ) : null}
    </Box>
  );
}

export function AIAssessmentCards({
  assessments,
  currentEventId,
  onSelectEvent,
  collapseProvenance = false,
}: AIAssessmentCardsProps) {
  const groups = groupAssessments(assessments);
  if (groups.length === 0) return null;
  // A rank compares the conclusions of different workers: one worker, or
  // workers that all agree, leave nothing to rank.
  const ranked = groups.length > 1 && workerCount(assessments) > 1;

  return (
    <Stack gap="xs">
      {groups.map((consensus) => (
        <AssessmentCard
          key={consensus.key}
          consensus={consensus}
          ranked={ranked}
          collapseProvenance={collapseProvenance}
          currentEventId={currentEventId}
          onSelectEvent={onSelectEvent}
        />
      ))}
    </Stack>
  );
}
