import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Alert,
  Badge,
  Box,
  Button,
  Center,
  Group,
  Loader,
  Menu,
  Modal,
  ScrollArea,
  SegmentedControl,
  Stack,
  Text,
  Textarea,
  Tooltip,
  UnstyledButton,
} from '@mantine/core';
import {
  IconAlertCircle,
  IconArrowDown,
  IconArrowUp,
  IconBox,
  IconBraces,
  IconBrowser,
  IconChevronDown,
  IconClock,
  IconDatabase,
  IconDownload,
  IconEyeOff,
  IconFile,
  IconFileText,
  IconFileTypeCsv,
  IconFileTypeHtml,
  IconInfoCircle,
  IconKey,
  IconListDetails,
  IconMessageCircle,
  IconRefresh,
  IconRestore,
  IconRobot,
  IconServer,
  IconSettingsAutomation,
  IconStarFilled,
  IconTag,
  IconTerminal2,
  IconUser,
  IconUserScan,
  IconWorldDownload,
} from '@tabler/icons-react';
import * as api from '../api/client';
import type {
  AIAssessment,
  AnnotationCategory,
  BookmarkAnnotation,
  CaseAnnotationType,
  CaseEvent,
  CaseDispositionReason,
  CaseLane,
  CaseLaneTotals,
  Comment,
  EventDetail,
  EventSummary,
  TagAnnotation,
  ThreatVerdict,
} from '../api/types';
import { getObjectTypeColor } from '../theme';
import { getCommentDisplayText } from '../utils/annotationPresentation';
import { formatEventTime, formatUtcDateTime, getEventTimeState } from '../utils/eventTime';
import { getThorScoreBand, type ThorScoreBand } from '../utils/thorScore';
import { EvidenceDisclosure } from './EvidenceDisclosure';
import './CaseView.css';

type CaseTypeFilter = 'all' | CaseAnnotationType;
type CaseSortDirection = 'asc' | 'desc';

interface CaseViewProps {
  selectedEventId: string | null;
  refreshVersion: number;
  onSelectEvent: (event: EventSummary) => void;
  onAnnotationsChanged?: () => void | Promise<void>;
  onOpenContextMenu?: (event: CaseEvent, position: { x: number; y: number }) => void;
}

const PAGE_SIZE = 50;
const UNDO_DISMISSAL_DURATION_MS = 3000;
const ALL_ANNOTATION_TYPES: CaseAnnotationType[] = ['assessment', 'comment', 'tag', 'bookmark'];
const ALL_CATEGORIES: AnnotationCategory[] = ['human', 'agent'];
const EMPTY_LANE_TOTALS: CaseLaneTotals = {
  actionable: 0,
  needs_review: 0,
  ai_cleared: 0,
  dismissed: 0,
};
const CASE_LANE_DETAILS: Record<CaseLane, {
  label: string;
  emptyTitle: string;
  emptyDescription: string;
}> = {
  actionable: {
    label: 'Actionable',
    emptyTitle: 'No actionable findings',
    emptyDescription: 'Malicious or suspicious AI assessments and analyst-marked findings appear here.',
  },
  needs_review: {
    label: 'Needs review',
    emptyTitle: 'Nothing needs review',
    emptyDescription: 'Unknown, low-confidence, conflicting, and unclassified AI findings appear here.',
  },
  ai_cleared: {
    label: 'AI-cleared',
    emptyTitle: 'No AI-cleared findings',
    emptyDescription: 'High-confidence findings assessed as benign by AI appear here.',
  },
  dismissed: {
    label: 'Dismissed',
    emptyTitle: 'No dismissed findings',
    emptyDescription: 'Findings dismissed by an analyst appear here and can be restored.',
  },
};
const DISPOSITION_REASONS: Array<{ value: CaseDispositionReason; label: string }> = [
  { value: 'not_relevant', label: 'Not relevant' },
  { value: 'incorrect_ai_interpretation', label: 'Incorrect AI interpretation' },
  { value: 'false_positive', label: 'False positive' },
  { value: 'benign_expected', label: 'Benign / expected' },
  { value: 'duplicate', label: 'Duplicate' },
  { value: 'out_of_scope', label: 'Out of scope' },
  { value: 'other', label: 'Other' },
];

function dispositionReasonLabel(reason: CaseDispositionReason | undefined): string {
  return DISPOSITION_REASONS.find((item) => item.value === reason)?.label || 'Dismissed';
}

function responseLaneTotals(
  laneTotals: CaseLaneTotals | undefined,
  selectedLane: CaseLane,
  selectedTotal: number,
  dismissedTotal = 0,
): CaseLaneTotals {
  if (laneTotals) {
    return {
      actionable: laneTotals.actionable || 0,
      needs_review: laneTotals.needs_review || 0,
      ai_cleared: laneTotals.ai_cleared || 0,
      dismissed: laneTotals.dismissed || 0,
    };
  }
  return {
    ...EMPTY_LANE_TOTALS,
    [selectedLane]: selectedTotal,
    dismissed: selectedLane === 'dismissed' ? selectedTotal : dismissedTotal,
  };
}

function formatDayKey(event: CaseEvent): string {
  if (getEventTimeState(event) !== 'timed') return 'untimed';
  const date = new Date(event.ts);
  return Number.isNaN(date.getTime()) ? 'invalid' : date.toISOString().slice(0, 10);
}

function formatDayLabel(dayKey: string): string {
  if (dayKey === 'untimed') return 'UNTIMED EVIDENCE';
  if (dayKey === 'invalid') return 'INVALID TIMESTAMPS';
  const date = new Date(`${dayKey}T00:00:00Z`);
  return date.toLocaleDateString('en-GB', {
    day: '2-digit',
    month: 'short',
    year: 'numeric',
    timeZone: 'UTC',
  }).toUpperCase();
}

function formatEventClock(event: CaseEvent): string {
  if (getEventTimeState(event) !== 'timed') return '—';
  const date = new Date(event.ts);
  if (Number.isNaN(date.getTime())) return '—';
  return date.toISOString().slice(11, 16);
}

const SCORE_BAND_COLORS = {
  unscored: 'dark.4',
  info: 'forensicGreen.4',
  notice: 'forensicBlue.4',
  warning: 'forensicYellow.5',
  alert: 'red.6',
} satisfies Record<ThorScoreBand, string>;

function scoreColor(score: number): string {
  return SCORE_BAND_COLORS[getThorScoreBand(score)];
}

function categoryColor(category: AnnotationCategory): 'forensicGreen' | 'forensicBlue' {
  return category === 'agent' ? 'forensicBlue' : 'forensicGreen';
}

function categoryLabel(category: AnnotationCategory): string {
  return category === 'agent' ? 'AI Worker' : 'Analyst';
}

function getObjectTypeIcon(objectType: string) {
  const type = objectType.trim().toLowerCase();
  if (type.includes('process')) return IconTerminal2;
  if (type.includes('registry value')) return IconDatabase;
  if (type.includes('registry')) return IconKey;
  if (type.includes('scheduled task') || type.includes('autorun')) return IconSettingsAutomation;
  if (type.includes('service')) return IconServer;
  if (type.includes('eventlog') || type === 'log line') return IconFileText;
  if (type.includes('web download')) return IconWorldDownload;
  if (type.includes('web page') || type.includes('browser')) return IconBrowser;
  if (type.includes('file') || type.includes('mft')) return IconFile;
  if (type.includes('wmi')) return IconBraces;
  if (type.includes('user')) return IconUserScan;
  if (type.includes('cache') || type.includes('jump list') || type.includes('shellbag')) {
    return IconListDetails;
  }
  if (type.includes('time') || type.includes('task')) return IconClock;
  return IconBox;
}

function ObjectTypeIdentity({ objectType }: { objectType: string }) {
  const color = getObjectTypeColor(objectType);
  const TypeIcon = getObjectTypeIcon(objectType);
  return (
    <Box
      aria-hidden="true"
      style={{
        width: 34,
        height: 34,
        flexShrink: 0,
        display: 'grid',
        placeItems: 'center',
        color,
        border: `1px solid color-mix(in srgb, ${color} 72%, transparent)`,
        borderRadius: 'var(--mantine-radius-sm)',
        background: `color-mix(in srgb, ${color} 12%, var(--mantine-color-dark-8))`,
        boxShadow: `inset 0 0 12px color-mix(in srgb, ${color} 8%, transparent)`,
      }}
    >
      <TypeIcon size={18} stroke={1.8} />
    </Box>
  );
}

function visibleTags(
  event: CaseEvent,
  typeFilter: CaseTypeFilter,
  categories: AnnotationCategory[],
): TagAnnotation[] {
  if (typeFilter !== 'all' && typeFilter !== 'tag') return [];
  const details = event.tag_details?.length
    ? event.tag_details
    : (event.tags || []).map((name) => ({ name, category: 'human' as const }));
  return details.filter((tag) => categories.includes(tag.category));
}

function visibleComments(
  event: CaseEvent,
  typeFilter: CaseTypeFilter,
  categories: AnnotationCategory[],
): Comment[] {
  if (typeFilter !== 'all' && typeFilter !== 'comment') return [];
  return (event.comments || []).filter((comment) => categories.includes(comment.category));
}

function visibleBookmarks(
  event: CaseEvent,
  typeFilter: CaseTypeFilter,
  categories: AnnotationCategory[],
): BookmarkAnnotation[] {
  if (typeFilter !== 'all' && typeFilter !== 'bookmark') return [];
  if (event.bookmarks?.length) {
    return event.bookmarks.filter((bookmark) => categories.includes(bookmark.category));
  }
  return (event.bookmark_categories || [])
    .filter((category) => categories.includes(category))
    .map((category) => ({
      event_id: event.event_id,
      label: '',
      category,
      created_at: '',
    }));
}

function visibleAssessments(
  event: CaseEvent,
  typeFilter: CaseTypeFilter,
  categories: AnnotationCategory[],
): AIAssessment[] {
  if (!categories.includes('agent')) return [];
  if (typeFilter !== 'all' && typeFilter !== 'assessment') return [];
  return event.ai_assessments || [];
}

const VERDICT_PRESENTATION: Record<ThreatVerdict, { label: string; color: string }> = {
  malicious: { label: 'Malicious', color: 'forensicRed' },
  suspicious: { label: 'Suspicious', color: 'forensicYellow' },
  benign: { label: 'Benign', color: 'forensicGreen' },
  unknown: { label: 'Unknown', color: 'gray' },
};

function assessmentConfidencePercentage(confidence: number): number {
  if (!Number.isFinite(confidence)) return 0;
  const percentage = confidence <= 1 ? confidence * 100 : confidence;
  return Math.round(Math.max(0, Math.min(100, percentage)));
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

interface AssessmentConsensus {
  key: string;
  verdict: ThreatVerdict;
  decisive: boolean;
  assessments: AIAssessment[];
  representative: AIAssessment;
  confidenceMin: number;
  confidenceMax: number;
  evidenceCount: number;
}

const VERDICT_ORDER: Record<ThreatVerdict, number> = {
  malicious: 0,
  suspicious: 1,
  unknown: 2,
  benign: 3,
};

function compareAssessments(left: AIAssessment, right: AIAssessment): number {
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

  return Array.from(grouped.entries()).map(([key, members]) => {
    const sorted = [...members].sort(compareAssessments);
    const confidences = sorted.map((assessment) => (
      assessmentConfidencePercentage(assessment.confidence)
    ));
    const evidenceIDs = new Set(sorted.flatMap((assessment) => assessment.evidence_event_ids || []));
    return {
      key,
      verdict: sorted[0].verdict,
      decisive: normalizedAssessmentConfidence(sorted[0].confidence) >= 0.7,
      assessments: sorted,
      representative: sorted[0],
      confidenceMin: Math.min(...confidences),
      confidenceMax: Math.max(...confidences),
      evidenceCount: evidenceIDs.size,
    };
  }).sort((left, right) => {
    const verdictComparison = VERDICT_ORDER[left.verdict] - VERDICT_ORDER[right.verdict];
    if (verdictComparison !== 0) return verdictComparison;
    if (left.decisive !== right.decisive) return left.decisive ? -1 : 1;
    return left.key.localeCompare(right.key);
  });
}

function assessmentConfidenceRange(consensus: AssessmentConsensus): string {
  if (consensus.confidenceMin === consensus.confidenceMax) {
    return `${consensus.confidenceMin}% confidence`;
  }
  return `${consensus.confidenceMin}–${consensus.confidenceMax}% confidence`;
}

function AssessmentBlock({ consensus }: { consensus: AssessmentConsensus }) {
  const { representative } = consensus;
  const verdict = VERDICT_PRESENTATION[consensus.verdict] || VERDICT_PRESENTATION.unknown;
  const assessedAt = assessmentTimestamp(representative);
  const model = [representative.provider, representative.model].filter(Boolean).join(' / ');
  const worker = representative.worker_version ? `worker ${representative.worker_version}` : '';
  const workerCount = new Set(consensus.assessments.map((assessment, index) => (
    assessment.run_id || `${assessment.scenario_id || 'assessment'}:${index}`
  ))).size;

  return (
    <Box className="case-ai-assessment" data-verdict={consensus.verdict}>
      <Group justify="space-between" gap="xs" mb={5} wrap="wrap">
        <Group gap={6}>
          <IconRobot size={14} />
          <Text size="xs" fw={750} c="forensicBlue.3">
            AI Assessment
          </Text>
          <Badge size="xs" variant="outline" color="forensicBlue">
            {workerCount === 1 ? '1 worker' : `${workerCount} workers agree`}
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
        {representative.summary}
      </Text>
      <Stack className="case-ai-assessment-sources" gap={2} mt={6}>
        {consensus.assessments.map((assessment, index) => (
          <Group
            key={`${assessment.scenario_id || 'assessment'}:${assessment.run_id || index}`}
            gap={6}
            wrap="wrap"
          >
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
          </Group>
        ))}
      </Stack>
      {(model || worker || assessedAt || consensus.evidenceCount > 0) && (
        <Group gap="xs" mt={6} wrap="wrap">
          {model && <Text size="xs" c="dimmed" ff="monospace">{model}</Text>}
          {worker && <Text size="xs" c="dimmed" ff="monospace">{worker}</Text>}
          {consensus.evidenceCount > 0 && (
            <Text size="xs" c="dimmed" ff="monospace">
              {consensus.evidenceCount} evidence reference{consensus.evidenceCount === 1 ? '' : 's'}
            </Text>
          )}
          {assessedAt && (
            <Text size="xs" c="dimmed" ff="monospace">
              {formatUtcDateTime(assessedAt)}
            </Text>
          )}
        </Group>
      )}
    </Box>
  );
}

function EarlierAINotes({ comments }: { comments: Comment[] }) {
  if (comments.length === 0) return null;
  return (
    <details className="case-earlier-ai-notes">
      <summary>
        <IconChevronDown className="case-earlier-ai-notes-chevron" size={14} />
        <IconRobot size={14} />
        <span>Earlier AI notes ({comments.length})</span>
      </summary>
      <Stack gap="xs" mt="xs">
        {comments.map((comment) => (
          <CommentBlock key={comment.id} comment={comment} />
        ))}
      </Stack>
    </details>
  );
}

function CommentBlock({
  comment,
}: {
  comment: Comment;
}) {
  const isAgent = comment.category === 'agent';
  const color = categoryColor(comment.category);
  return (
    <Box
      px="sm"
      py="xs"
      style={{
        borderLeft: `3px solid var(--mantine-color-${color}-5)`,
        background: isAgent
          ? 'color-mix(in srgb, var(--mantine-color-forensicBlue-9) 34%, var(--mantine-color-dark-7))'
          : 'color-mix(in srgb, var(--mantine-color-forensicGreen-9) 30%, var(--mantine-color-dark-7))',
      }}
    >
      <Group gap={6} mb={4}>
        {isAgent ? <IconRobot size={14} /> : <IconUser size={14} />}
        <Text size="xs" fw={700} c={`${color}.3`}>
          {categoryLabel(comment.category)}
        </Text>
      </Group>
      <Text
        className="case-event-comment-text"
        size="sm"
        c="gray.1"
        style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}
      >
        {getCommentDisplayText(comment)}
      </Text>
    </Box>
  );
}

function snapshotValue(value: string | undefined): string {
  return value?.trim() || '—';
}

function EventSnapshot({
  event,
  comments,
  collapseAuditTrail,
  onSelectRelatedEvent,
}: {
  event: CaseEvent;
  comments: Comment[];
  collapseAuditTrail: boolean;
  onSelectRelatedEvent: (event: EventDetail) => void;
}) {
  const objectTypeColor = getObjectTypeColor(event.object_type);
  const fields = [
    { label: 'Type', value: snapshotValue(event.object_type), color: objectTypeColor },
    { label: 'Timeline time', value: formatEventTime(event, true) },
    { label: 'Time kind', value: snapshotValue(event.time_kind) },
    ...(event.time_basis
      ? [{ label: 'Time basis', value: snapshotValue(event.time_basis) }]
      : []),
    ...(event.observed_at
      ? [{ label: 'Observed at', value: formatUtcDateTime(event.observed_at) }]
      : []),
    ...(event.record_kind
      ? [{ label: 'Record role', value: snapshotValue(event.record_kind) }]
      : []),
    ...(event.source_file
      ? [{
          label: 'Source',
          value: `${event.source_file}${event.source_line ? `:${event.source_line}` : ''}`,
          wide: true,
        }]
      : []),
    { label: 'Entity', value: snapshotValue(event.entity) },
    { label: 'Object ID', value: snapshotValue(event.object_id), wide: true },
  ];
  const evidenceComments = comments.filter(
    (comment) => comment.category === 'agent' && comment.provenance,
  );
  const evidenceDisclosures = evidenceComments.map((comment) => (
    <EvidenceDisclosure
      key={comment.id}
      provenance={comment.provenance}
      currentEventId={event.event_id}
      onSelectEvent={onSelectRelatedEvent}
    />
  ));

  return (
    <Box className="case-event-snapshot">
      <Group gap={6} mb="xs">
        <IconInfoCircle size={14} color="var(--mantine-color-forensicBlue-4)" />
        <Text size="xs" fw={750} tt="uppercase" c="gray.3" style={{ letterSpacing: '0.06em' }}>
          Evidence snapshot
        </Text>
      </Group>

      <Box component="dl" className="case-event-snapshot-grid">
        {fields.map((field) => (
          <Box
            component="div"
            key={field.label}
            className={`case-event-snapshot-field${field.wide ? ' case-event-snapshot-field--wide' : ''}`}
          >
            <Text component="dt" size="xs" fw={800} tt="uppercase" c="forensicBlue.3">
              {field.label}
            </Text>
            <Text
              component="dd"
              size="xs"
              ff="monospace"
              title={field.value}
              style={{ color: field.color || 'var(--mantine-color-forensicGreen-3)' }}
            >
              {field.value}
            </Text>
          </Box>
        ))}
      </Box>

      {collapseAuditTrail && evidenceComments.length > 1 ? (
        <details className="case-event-audit-trail">
          <summary>
            <IconChevronDown className="case-event-audit-trail-chevron" size={14} />
            <span>Audit trail ({evidenceComments.length} worker runs)</span>
          </summary>
          <Stack gap={0} mt={4}>
            {evidenceDisclosures}
          </Stack>
        </details>
      ) : evidenceDisclosures}
    </Box>
  );
}

function CaseEventCard({
  event,
  selected,
  actionBusy,
  actionDisabled,
  typeFilter,
  categories,
  onSelect,
  onSelectRelatedEvent,
  onDismiss,
  onRequestOtherReason,
  onRestore,
  onOpenContextMenu,
}: {
  event: CaseEvent;
  selected: boolean;
  actionBusy: boolean;
  actionDisabled: boolean;
  typeFilter: CaseTypeFilter;
  categories: AnnotationCategory[];
  onSelect: () => void;
  onSelectRelatedEvent: (event: EventDetail) => void;
  onDismiss: (reason: CaseDispositionReason) => void;
  onRequestOtherReason: () => void;
  onRestore: () => void;
  onOpenContextMenu?: (position: { x: number; y: number }) => void;
}) {
  const comments = visibleComments(event, typeFilter, categories);
  const assessments = visibleAssessments(event, typeFilter, categories);
  const assessmentGroups = groupAssessments(assessments);
  const assessmentRunKeys = new Set((event.ai_assessments || [])
    .filter((assessment) => Boolean(assessment.run_id))
    .map((assessment) => `${assessment.event_id}\u0000${assessment.run_id}`));
  const exposeAllComments = typeFilter === 'comment';
  const hasStructuredAssessments = (event.ai_assessments || []).length > 0;
  const humanComments = comments.filter((comment) => comment.category === 'human');
  const agentComments = comments.filter((comment) => comment.category === 'agent');
  const assessmentBackedComments = exposeAllComments ? [] : agentComments.filter((comment) => (
    Boolean(comment.provenance?.run_id)
      && assessmentRunKeys.has(`${comment.event_id}\u0000${comment.provenance?.run_id}`)
  ));
  const assessmentBackedCommentIDs = new Set(assessmentBackedComments.map((comment) => comment.id));
  const unmatchedAgentComments = agentComments.filter((comment) => !assessmentBackedCommentIDs.has(comment.id));
  const expandedComments = exposeAllComments
    ? comments
    : hasStructuredAssessments
      ? humanComments
      : comments;
  const earlierAgentNotes = !exposeAllComments && hasStructuredAssessments
    ? unmatchedAgentComments
    : [];
  const tags = visibleTags(event, typeFilter, categories);
  const bookmarks = visibleBookmarks(event, typeFilter, categories);
  const objectTypeColor = getObjectTypeColor(event.object_type);
  const eventTitle = event.title || event.entity || 'Untitled event';
  const isDismissed = event.case_lane === 'dismissed'
    || event.case_disposition?.disposition === 'dismissed';
  const hasNarrative = expandedComments.length > 0
    || assessmentGroups.length > 0
    || earlierAgentNotes.length > 0;

  return (
    <Box
      className={`case-event-card${isDismissed ? ' case-event-card--dismissed' : ''}`}
      onContextMenu={(contextMenuEvent) => {
        if (!onOpenContextMenu) return;
        contextMenuEvent.preventDefault();
        onOpenContextMenu({ x: contextMenuEvent.clientX, y: contextMenuEvent.clientY });
      }}
      style={{
        position: 'relative',
        overflow: 'hidden',
        border: `1px solid ${selected ? objectTypeColor : 'var(--mantine-color-dark-5)'}`,
        borderLeft: `4px solid ${objectTypeColor}`,
        borderRadius: 'var(--mantine-radius-sm)',
        background: selected
          ? `color-mix(in srgb, ${objectTypeColor} 9%, var(--mantine-color-dark-7))`
          : 'var(--mantine-color-dark-7)',
        boxShadow: selected ? `0 0 20px color-mix(in srgb, ${objectTypeColor} 16%, transparent)` : undefined,
        contentVisibility: 'auto',
        containIntrinsicSize: '0 180px',
      }}
    >
      <Group
        justify="space-between"
        wrap="nowrap"
        px="md"
        py="sm"
        style={{
          borderBottom: '1px solid var(--mantine-color-dark-5)',
          background: `color-mix(in srgb, ${objectTypeColor} 5%, transparent)`,
        }}
      >
        <UnstyledButton
          onClick={onSelect}
          aria-label={`Open case event ${eventTitle}`}
          aria-pressed={selected}
          style={{ display: 'block', flex: 1, minWidth: 0, color: 'inherit', textAlign: 'left' }}
        >
          <Group gap="sm" wrap="nowrap" style={{ minWidth: 0 }}>
            <ObjectTypeIdentity objectType={event.object_type} />
            <Stack gap={1} style={{ minWidth: 0 }}>
              <Text
                size="xs"
                fw={800}
                tt="uppercase"
                truncate
                title={event.object_type}
                style={{ color: objectTypeColor, letterSpacing: '0.08em', lineHeight: 1.15 }}
              >
                {event.object_type}
              </Text>
              <Text size="sm" fw={700} truncate title={eventTitle}>
                {eventTitle}
              </Text>
            </Stack>
          </Group>
        </UnstyledButton>
        <Group gap="xs" wrap="nowrap" style={{ flexShrink: 0 }}>
          {event.score > 0 && (
            <Badge size="sm" variant="filled" color={scoreColor(event.score)}>
              {Math.round(event.score)}
            </Badge>
          )}
          {bookmarks.length > 0 && (
            <Tooltip label={`${bookmarks.length} visible bookmark${bookmarks.length === 1 ? '' : 's'}`}>
              <IconStarFilled
                size={17}
                color="var(--mantine-color-forensicYellow-4)"
                style={{ flexShrink: 0 }}
              />
            </Tooltip>
          )}
          {isDismissed ? (
              <Tooltip label="Restore to case">
                <Button
                  size="compact-xs"
                  variant="subtle"
                  color="gray"
                  leftSection={actionBusy ? <Loader size={12} /> : <IconRestore size={14} />}
                  aria-label={`Restore ${eventTitle} to case`}
                  disabled={actionDisabled}
                  onClick={onRestore}
                >
                  Restore
                </Button>
              </Tooltip>
            ) : (
              <Menu shadow="md" width={245} position="bottom-end">
                <Menu.Target>
                  <Tooltip label="Remove from case">
                    <Button
                      size="compact-xs"
                      variant="subtle"
                      color="gray"
                      px={7}
                      aria-label={`Remove ${eventTitle} from case`}
                      disabled={actionDisabled}
                    >
                      {actionBusy ? <Loader size={13} /> : <IconEyeOff size={16} />}
                    </Button>
                  </Tooltip>
                </Menu.Target>
                <Menu.Dropdown>
                  <Menu.Label>Remove from case as…</Menu.Label>
                  {DISPOSITION_REASONS.map((reason) => (
                    <Menu.Item
                      key={reason.value}
                      leftSection={<IconEyeOff size={14} />}
                      onClick={() => reason.value === 'other'
                        ? onRequestOtherReason()
                        : onDismiss(reason.value)}
                    >
                      {reason.label}
                    </Menu.Item>
                  ))}
                </Menu.Dropdown>
              </Menu>
          )}
        </Group>
      </Group>

      {isDismissed && (
        <Group className="case-event-disposition" gap="xs" wrap="nowrap">
          <IconEyeOff size={15} />
          <Text size="xs" fw={700}>
            Removed from case · {dispositionReasonLabel(event.case_disposition?.reason)}
          </Text>
          {event.case_disposition?.note && (
            <Text size="xs" c="dimmed" truncate title={event.case_disposition.note}>
              {event.case_disposition.note}
            </Text>
          )}
        </Group>
      )}

      {hasNarrative ? (
        <Box className="case-event-content">
          <Stack className="case-event-narrative" gap="xs">
            {assessmentGroups.map((consensus) => (
              <AssessmentBlock
                key={consensus.key}
                consensus={consensus}
              />
            ))}
            {expandedComments.map((comment) => (
              <CommentBlock key={comment.id} comment={comment} />
            ))}
            <EarlierAINotes comments={earlierAgentNotes} />
          </Stack>

          <EventSnapshot
            event={event}
            comments={comments}
            collapseAuditTrail={typeFilter !== 'comment' && hasStructuredAssessments}
            onSelectRelatedEvent={onSelectRelatedEvent}
          />
        </Box>
      ) : null}

      {(tags.length > 0 || bookmarks.length > 0) && (
        <Stack
          className={`case-event-annotations${!hasNarrative ? ' case-event-annotations--compact' : ''}`}
          gap="xs"
        >
          {tags.length > 0 && (
            <Group gap={6}>
              <IconTag size={14} color="var(--mantine-color-dark-2)" />
              {tags.map((tag, index) => (
                <Badge
                  key={`${tag.category}:${tag.name}:${index}`}
                  size="sm"
                  variant="light"
                  color={categoryColor(tag.category)}
                  leftSection={tag.category === 'agent' ? <IconRobot size={10} /> : <IconUser size={10} />}
                >
                  {tag.name}
                </Badge>
              ))}
            </Group>
          )}

          {bookmarks.map((bookmark, index) => (
            <Group key={`${bookmark.category}:${index}`} gap={7}>
              <IconStarFilled size={14} color="var(--mantine-color-forensicYellow-4)" />
              <Text size="xs" c={`${categoryColor(bookmark.category)}.3`} fw={600}>
                {bookmark.label || `Bookmarked by ${categoryLabel(bookmark.category)}`}
              </Text>
            </Group>
          ))}
        </Stack>
      )}
    </Box>
  );
}

export function CaseView({
  selectedEventId,
  refreshVersion,
  onSelectEvent,
  onAnnotationsChanged,
  onOpenContextMenu,
}: CaseViewProps) {
  const [typeFilter, setTypeFilter] = useState<CaseTypeFilter>('all');
  const [lane, setLane] = useState<CaseLane>('actionable');
  const [sortDirection, setSortDirection] = useState<CaseSortDirection>('desc');
  const [categories, setCategories] = useState<AnnotationCategory[]>(ALL_CATEGORIES);
  const [events, setEvents] = useState<CaseEvent[]>([]);
  const [total, setTotal] = useState(0);
  const [laneTotals, setLaneTotals] = useState<CaseLaneTotals>(EMPTY_LANE_TOTALS);
  const [hasMore, setHasMore] = useState(false);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [actionEventId, setActionEventId] = useState<string | null>(null);
  const [undoDismissal, setUndoDismissal] = useState<{ eventId: string; title: string } | null>(null);
  const [otherReasonEvent, setOtherReasonEvent] = useState<CaseEvent | null>(null);
  const [otherReasonNote, setOtherReasonNote] = useState('');
  const [retryVersion, setRetryVersion] = useState(0);
  const viewportRef = useRef<HTMLDivElement>(null);
  const requestIdRef = useRef(0);
  const pageAbortRef = useRef<AbortController | null>(null);
  const loadingMoreRef = useRef(false);
  const actionEventIdRef = useRef<string | null>(null);
  const displayedDatasetKeyRef = useRef<string | null>(null);

  const queryTypes = useMemo(
    () => typeFilter === 'all' ? ALL_ANNOTATION_TYPES : [typeFilter],
    [typeFilter],
  );
  const datasetKey = `${queryTypes.join(',')}|${categories.join(',')}|${lane}|${sortDirection}`;
  const datasetKeyRef = useRef(datasetKey);
  datasetKeyRef.current = datasetKey;
  const filterKey = `${datasetKey}|${refreshVersion}|${retryVersion}`;

  useEffect(() => {
    const requestId = requestIdRef.current + 1;
    requestIdRef.current = requestId;
    pageAbortRef.current?.abort();
    loadingMoreRef.current = false;
    setLoadingMore(false);

    if (displayedDatasetKeyRef.current !== datasetKey) {
      displayedDatasetKeyRef.current = null;
      setEvents([]);
      setTotal(0);
      setHasMore(false);
    }

    if (categories.length === 0) {
      setEvents([]);
      setTotal(0);
      setHasMore(false);
      setLaneTotals(EMPTY_LANE_TOTALS);
      setError(null);
      setLoading(false);
      displayedDatasetKeyRef.current = datasetKey;
      return;
    }

    const controller = new AbortController();
    pageAbortRef.current = controller;
    setLoading(true);
    setError(null);
    api.getCaseEvents({
      types: queryTypes,
      categories,
      lane,
      sortDirection,
      limit: PAGE_SIZE,
      offset: 0,
    }, controller.signal).then((data) => {
      if (controller.signal.aborted || requestId !== requestIdRef.current) return;
      setEvents(data.events || []);
      setTotal(data.total || 0);
      setLaneTotals(responseLaneTotals(
        data.lane_totals,
        lane,
        data.total || 0,
        data.dismissed_total || 0,
      ));
      setHasMore(data.has_more);
      displayedDatasetKeyRef.current = datasetKey;
    }).catch((loadError: unknown) => {
      if (controller.signal.aborted || requestId !== requestIdRef.current) return;
      // Keep the last successful filter result visible while offering a retry.
      // Clearing it here turns a short transport interruption into a blank view.
      setHasMore(false);
      setError(loadError instanceof Error ? loadError.message : 'Failed to load case events');
    }).finally(() => {
      if (!controller.signal.aborted && requestId === requestIdRef.current) {
        setLoading(false);
      }
    });

    return () => controller.abort();
    // filterKey captures the complete serialized query and explicit refreshes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [filterKey]);

  const loadMore = useCallback(async () => {
    if (loading || loadingMoreRef.current || !hasMore || categories.length === 0) return;
    const requestId = requestIdRef.current;
    const requestDatasetKey = datasetKeyRef.current;
    const controller = new AbortController();
    pageAbortRef.current = controller;
    loadingMoreRef.current = true;
    setLoadingMore(true);
    try {
      const data = await api.getCaseEvents({
        types: queryTypes,
        categories,
        lane,
        sortDirection,
        limit: PAGE_SIZE,
        offset: events.length,
      }, controller.signal);
      if (
        controller.signal.aborted ||
        requestId !== requestIdRef.current ||
        requestDatasetKey !== datasetKeyRef.current
      ) return;
      setEvents((current) => {
        const existingIDs = new Set(current.map((event) => event.event_id));
        return [...current, ...(data.events || []).filter((event) => !existingIDs.has(event.event_id))];
      });
      setTotal(data.total || 0);
      setLaneTotals(responseLaneTotals(
        data.lane_totals,
        lane,
        data.total || 0,
        data.dismissed_total || 0,
      ));
      setHasMore(data.has_more);
    } catch (loadError) {
      if (
        controller.signal.aborted ||
        requestId !== requestIdRef.current ||
        requestDatasetKey !== datasetKeyRef.current
      ) return;
      setError(loadError instanceof Error ? loadError.message : 'Failed to load more case events');
    } finally {
      if (pageAbortRef.current === controller) {
        loadingMoreRef.current = false;
        pageAbortRef.current = null;
        if (!controller.signal.aborted) setLoadingMore(false);
      }
    }
  }, [categories, events.length, hasMore, lane, loading, queryTypes, sortDirection]);

  const beginAction = useCallback((eventId: string) => {
    if (actionEventIdRef.current !== null) return false;
    actionEventIdRef.current = eventId;
    setActionEventId(eventId);
    setActionError(null);
    return true;
  }, []);

  const finishAction = useCallback((eventId: string) => {
    if (actionEventIdRef.current !== eventId) return;
    actionEventIdRef.current = null;
    setActionEventId(null);
  }, []);

  const refreshAfterAction = useCallback(() => {
    pageAbortRef.current?.abort();
    requestIdRef.current += 1;
    loadingMoreRef.current = false;
    setLoadingMore(false);
    setRetryVersion((current) => current + 1);
  }, []);

  const notifyAnnotationsChanged = useCallback(() => {
    void Promise.resolve(onAnnotationsChanged?.()).catch((notificationError: unknown) => {
      console.error('Failed to refresh annotations after case decision:', notificationError);
    });
  }, [onAnnotationsChanged]);

  const dismissEvent = useCallback(async (
    event: CaseEvent,
    reason: CaseDispositionReason,
    note?: string,
  ) => {
    if (!beginAction(event.event_id)) return false;
    const actionDatasetKey = datasetKeyRef.current;
    try {
      await api.dismissCaseEvent(event.event_id, reason, note);
      if (datasetKeyRef.current === actionDatasetKey) {
        setEvents((current) => current.filter((item) => item.event_id !== event.event_id));
        setTotal((current) => Math.max(0, current - 1));
      }
      setUndoDismissal({
        eventId: event.event_id,
        title: event.title || event.entity || 'Untitled event',
      });
      notifyAnnotationsChanged();
      refreshAfterAction();
      return true;
    } catch (dismissError) {
      setActionError(dismissError instanceof Error ? dismissError.message : 'Failed to remove event from case');
      return false;
    } finally {
      finishAction(event.event_id);
    }
  }, [beginAction, finishAction, notifyAnnotationsChanged, refreshAfterAction]);

  const restoreEvent = useCallback(async (eventId: string) => {
    if (!beginAction(eventId)) return false;
    const actionDatasetKey = datasetKeyRef.current;
    const removeFromCurrentView = lane === 'dismissed';
    try {
      await api.restoreCaseEvent(eventId);
      setUndoDismissal((current) => current?.eventId === eventId ? null : current);
      if (datasetKeyRef.current === actionDatasetKey && removeFromCurrentView) {
        setEvents((current) => current.filter((item) => item.event_id !== eventId));
        setTotal((current) => Math.max(0, current - 1));
      }
      notifyAnnotationsChanged();
      refreshAfterAction();
      return true;
    } catch (restoreError) {
      setActionError(restoreError instanceof Error ? restoreError.message : 'Failed to restore event to case');
      return false;
    } finally {
      finishAction(eventId);
    }
  }, [beginAction, finishAction, lane, notifyAnnotationsChanged, refreshAfterAction]);

  const handleScroll = useCallback(() => {
    const viewport = viewportRef.current;
    if (!viewport) return;
    if (viewport.scrollHeight - viewport.scrollTop - viewport.clientHeight < 320) {
      void loadMore();
    }
  }, [loadMore]);

  useEffect(() => {
    const viewport = viewportRef.current;
    if (!viewport) return;
    viewport.addEventListener('scroll', handleScroll, { passive: true });
    return () => viewport.removeEventListener('scroll', handleScroll);
  }, [handleScroll]);

  useEffect(() => {
    if (!undoDismissal) return;
    const eventId = undoDismissal.eventId;
    const timeout = window.setTimeout(() => {
      setUndoDismissal((current) => current?.eventId === eventId ? null : current);
    }, UNDO_DISMISSAL_DURATION_MS);
    return () => window.clearTimeout(timeout);
  }, [undoDismissal]);

  const groupedEvents = useMemo(() => {
    const groups: Array<{ dayKey: string; events: CaseEvent[] }> = [];
    for (const event of events) {
      const dayKey = formatDayKey(event);
      const lastGroup = groups[groups.length - 1];
      if (!lastGroup || lastGroup.dayKey !== dayKey) {
        groups.push({ dayKey, events: [event] });
      } else {
        lastGroup.events.push(event);
      }
    }
    return groups;
  }, [events]);

  const toggleCategory = (category: AnnotationCategory) => {
    setCategories((current) => current.includes(category)
      ? current.filter((value) => value !== category)
      : ALL_CATEGORIES.filter((value) => value === category || current.includes(value)));
  };

  const toggleSortDirection = () => {
    pageAbortRef.current?.abort();
    viewportRef.current?.scrollTo({ top: 0 });
    setEvents([]);
    setTotal(0);
    setHasMore(false);
    setLoading(true);
    setSortDirection((current) => current === 'desc' ? 'asc' : 'desc');
  };

  return (
    <Box
      style={{
        display: 'flex',
        flex: 1,
        minHeight: 0,
        flexDirection: 'column',
        background: 'var(--mantine-color-dark-8)',
      }}
    >
      <Group
        justify="space-between"
        gap="sm"
        px="md"
        py="sm"
        style={{
          flexShrink: 0,
          borderBottom: '1px solid var(--mantine-color-dark-5)',
          background: 'var(--mantine-color-dark-7)',
        }}
      >
        <Group gap="sm">
          <SegmentedControl
            size="xs"
            value={typeFilter}
            onChange={(value) => setTypeFilter(value as CaseTypeFilter)}
            data={[
              { value: 'all', label: 'All' },
              { value: 'assessment', label: 'Assessments' },
              { value: 'comment', label: 'Comments' },
              { value: 'tag', label: 'Tags' },
              { value: 'bookmark', label: 'Bookmarks' },
            ]}
          />
          <Group gap={6}>
            <Button
              variant={categories.includes('human') ? 'light' : 'subtle'}
              color="forensicGreen"
              leftSection={<IconUser size={13} />}
              onClick={() => toggleCategory('human')}
              aria-pressed={categories.includes('human')}
            >
              Human
            </Button>
            <Button
              variant={categories.includes('agent') ? 'light' : 'subtle'}
              color="forensicBlue"
              leftSection={<IconRobot size={13} />}
              onClick={() => toggleCategory('agent')}
              aria-pressed={categories.includes('agent')}
            >
              AI
            </Button>
          </Group>
          <SegmentedControl
            size="xs"
            value={lane}
            onChange={(value) => {
              const nextLane = value as CaseLane;
              if (nextLane === lane) return;
              pageAbortRef.current?.abort();
              setEvents([]);
              setTotal(0);
              setHasMore(false);
              setLoading(true);
              setLane(nextLane);
            }}
            data={(Object.keys(CASE_LANE_DETAILS) as CaseLane[]).map((caseLane) => ({
              value: caseLane,
              label: `${CASE_LANE_DETAILS[caseLane].label} (${laneTotals[caseLane].toLocaleString()})`,
            }))}
            aria-label="Case assessment lane"
          />
        </Group>

        <Group gap="sm">
          <Text size="xs" c="dimmed" ff="monospace">
            {loading && events.length === 0 ? 'Loading…' : `${total.toLocaleString()} case item${total === 1 ? '' : 's'}`}
          </Text>
          <Tooltip label={sortDirection === 'desc' ? 'Show oldest first' : 'Show newest first'}>
            <Button
              variant="subtle"
              color="gray"
              size="compact-sm"
              px={6}
              rightSection={sortDirection === 'desc'
                ? <IconArrowDown size={13} />
                : <IconArrowUp size={13} />}
              aria-label="Sort case events oldest first"
              aria-pressed={sortDirection === 'asc'}
              onClick={toggleSortDirection}
            >
              {sortDirection === 'desc' ? 'Newest first' : 'Oldest first'}
            </Button>
          </Tooltip>
          <Menu shadow="md" width={220} position="bottom-end">
            <Menu.Target>
              <Button
                variant="light"
                color="forensicBlue"
                size="compact-sm"
                leftSection={<IconDownload size={14} />}
                rightSection={<IconChevronDown size={12} />}
                disabled={categories.length === 0}
              >
                Export
              </Button>
            </Menu.Target>
            <Menu.Dropdown>
              <Menu.Label>Current case view</Menu.Label>
              <Menu.Item
                component="a"
                href={api.getCaseExportURL('csv', { types: queryTypes, categories, lane, sortDirection })}
                leftSection={<IconFileTypeCsv size={16} />}
              >
                Export CSV
              </Menu.Item>
              <Menu.Item
                component="a"
                href={api.getCaseExportURL('html', { types: queryTypes, categories, lane, sortDirection })}
                leftSection={<IconFileTypeHtml size={16} />}
              >
                Export HTML Report
              </Menu.Item>
            </Menu.Dropdown>
          </Menu>
          <Tooltip label="Refresh case view">
            <Button
              variant="subtle"
              color="gray"
              px={7}
              aria-label="Refresh case view"
              onClick={() => setRetryVersion((value) => value + 1)}
            >
              <IconRefresh size={14} />
            </Button>
          </Tooltip>
        </Group>
      </Group>

      {error && (
        <Alert
          m="sm"
          color="forensicRed"
          variant="light"
          icon={<IconAlertCircle size={16} />}
          title="Case view could not be loaded"
        >
          <Group justify="space-between" gap="sm">
            <Text size="xs">{error}</Text>
            <Button size="compact-xs" color="forensicRed" onClick={() => setRetryVersion((value) => value + 1)}>
              Retry
            </Button>
          </Group>
        </Alert>
      )}

      {actionError && (
        <Alert
          mx="sm"
          mt="sm"
          color="forensicRed"
          variant="light"
          icon={<IconAlertCircle size={16} />}
          title="Case decision could not be saved"
          withCloseButton
          onClose={() => setActionError(null)}
        >
          <Text size="xs">{actionError}</Text>
        </Alert>
      )}

      {undoDismissal && lane !== 'dismissed' && (
        <Alert
          mx="sm"
          mt="sm"
          color="gray"
          variant="light"
          icon={<IconEyeOff size={16} />}
          title="Removed from case"
          withCloseButton
          onClose={() => setUndoDismissal(null)}
        >
          <Group justify="space-between" gap="sm">
            <Text size="xs" truncate>{undoDismissal.title}</Text>
            <Button
              size="compact-xs"
              variant="light"
              color="forensicBlue"
              leftSection={actionEventId === undoDismissal.eventId
                ? <Loader size={12} />
                : <IconRestore size={13} />}
              disabled={actionEventId !== null}
              onClick={() => void restoreEvent(undoDismissal.eventId)}
            >
              Undo
            </Button>
          </Group>
        </Alert>
      )}

      <Modal
        opened={otherReasonEvent !== null}
        onClose={() => {
          if (actionEventId !== null) return;
          setOtherReasonEvent(null);
          setOtherReasonNote('');
        }}
        closeOnClickOutside={actionEventId === null}
        closeOnEscape={actionEventId === null}
        title="Remove from case"
        centered
        size="sm"
      >
        <Stack gap="sm">
          <Text size="sm" c="dimmed">
            Add an optional note explaining why this event is not part of the case.
          </Text>
          <Textarea
            label="Analyst note"
            placeholder="Reason for removing this event…"
            description={`${otherReasonNote.length.toLocaleString()} / 2,000 characters`}
            minRows={3}
            maxRows={7}
            maxLength={2000}
            autosize
            value={otherReasonNote}
            onChange={(changeEvent) => setOtherReasonNote(changeEvent.currentTarget.value)}
            autoFocus
          />
          <Group justify="flex-end">
            <Button
              variant="subtle"
              color="gray"
              disabled={actionEventId !== null}
              onClick={() => {
                setOtherReasonEvent(null);
                setOtherReasonNote('');
              }}
            >
              Cancel
            </Button>
            <Button
              color="forensicBlue"
              leftSection={<IconEyeOff size={14} />}
              loading={otherReasonEvent !== null && actionEventId === otherReasonEvent.event_id}
              disabled={actionEventId !== null}
              onClick={() => {
                if (!otherReasonEvent) return;
                const event = otherReasonEvent;
                const note = otherReasonNote;
                void dismissEvent(event, 'other', note).then((saved) => {
                  if (!saved) return;
                  setOtherReasonEvent(null);
                  setOtherReasonNote('');
                });
              }}
            >
              Remove from case
            </Button>
          </Group>
        </Stack>
      </Modal>

      <ScrollArea viewportRef={viewportRef} style={{ flex: 1 }} scrollbarSize={8}>
        {loading && events.length === 0 ? (
          <Center mih={320}><Loader size="sm" color="forensicBlue" /></Center>
        ) : events.length === 0 ? (
          <Center mih={360} px="lg">
            <Stack gap="xs" align="center" ta="center">
              <IconMessageCircle size={30} color="var(--mantine-color-dark-3)" />
              <Text size="sm" fw={650}>
                {categories.length === 0
                  ? 'No author selected'
                  : CASE_LANE_DETAILS[lane].emptyTitle}
              </Text>
              <Text size="xs" c="dimmed" maw={420}>
                {categories.length === 0
                  ? 'Select Human, AI, or both to show their annotations.'
                  : CASE_LANE_DETAILS[lane].emptyDescription}
              </Text>
            </Stack>
          </Center>
        ) : (
          <Box px={{ base: 'sm', sm: 'lg' }} py="md" maw={1180} mx="auto">
            {groupedEvents.map((group) => (
              <Box component="section" key={group.dayKey} mb="lg">
                <Box
                  style={{
                    display: 'grid',
                    gridTemplateColumns: '72px 24px minmax(0, 1fr)',
                    alignItems: 'center',
                  }}
                >
                  <Box />
                  <Box
                    aria-hidden="true"
                    style={{
                      justifySelf: 'center',
                      width: 9,
                      height: 9,
                      borderRadius: '50%',
                      border: '2px solid var(--mantine-color-forensicBlue-4)',
                      background: 'var(--mantine-color-dark-8)',
                      boxShadow: '0 0 10px rgba(18, 205, 244, 0.28)',
                    }}
                  />
                  <Group gap="sm" wrap="nowrap">
                    <Text size="xs" fw={700} ff="monospace" c="gray.1" style={{ whiteSpace: 'nowrap' }}>
                      {formatDayLabel(group.dayKey)}
                    </Text>
                    <Box style={{ height: 1, flex: 1, background: 'var(--mantine-color-dark-5)' }} />
                  </Group>
                </Box>

                {group.events.map((event, index) => {
                  const objectTypeColor = getObjectTypeColor(event.object_type);
                  return (
                    <Box
                    key={event.event_id}
                    style={{
                      display: 'grid',
                      gridTemplateColumns: '72px 24px minmax(0, 1fr)',
                      alignItems: 'stretch',
                    }}
                  >
                    <Text
                      size="xs"
                      ff="monospace"
                      c="dimmed"
                      ta="right"
                      pr="xs"
                      pt="md"
                    >
                      {formatEventClock(event)}
                    </Text>
                    <Box style={{ position: 'relative', minHeight: 92 }}>
                      <Box
                        aria-hidden="true"
                        style={{
                          position: 'absolute',
                          top: 0,
                          bottom: index === group.events.length - 1 ? -20 : 0,
                          left: '50%',
                          width: 1,
                          transform: 'translateX(-50%)',
                          background: 'var(--mantine-color-dark-4)',
                        }}
                      />
                      <Box
                        aria-hidden="true"
                        style={{
                          position: 'absolute',
                          top: 24,
                          left: '50%',
                          width: 10,
                          height: 10,
                          transform: 'translate(-50%, -50%)',
                          borderRadius: '50%',
                          border: '2px solid var(--mantine-color-dark-8)',
                          background: objectTypeColor,
                          boxShadow: `0 0 10px color-mix(in srgb, ${objectTypeColor} 55%, transparent)`,
                        }}
                      />
                      <Box
                        aria-hidden="true"
                        style={{
                          position: 'absolute',
                          top: 24,
                          left: '50%',
                          right: -12,
                          height: 1,
                          background: objectTypeColor,
                        }}
                      />
                    </Box>
                    <Box pb="sm" pl="xs">
                      <CaseEventCard
                        event={event}
                        selected={event.event_id === selectedEventId}
                        actionBusy={actionEventId === event.event_id}
                        actionDisabled={actionEventId !== null}
                        typeFilter={typeFilter}
                        categories={categories}
                        onSelect={() => onSelectEvent(event)}
                        onSelectRelatedEvent={onSelectEvent}
                        onDismiss={(reason) => void dismissEvent(event, reason)}
                        onRequestOtherReason={() => setOtherReasonEvent(event)}
                        onRestore={() => void restoreEvent(event.event_id)}
                        onOpenContextMenu={onOpenContextMenu
                          ? (position) => onOpenContextMenu(event, position)
                          : undefined}
                      />
                    </Box>
                    </Box>
                  );
                })}
              </Box>
            ))}

            {loadingMore && <Center py="md"><Loader size="xs" color="forensicBlue" /></Center>}
            {!hasMore && events.length > 0 && (
              <Center py="lg">
                <Text size="xs" c="dimmed" ff="monospace">
                  {sortDirection === 'desc'
                    ? `Beginning of ${CASE_LANE_DETAILS[lane].label.toLowerCase()} case evidence`
                    : `End of ${CASE_LANE_DETAILS[lane].label.toLowerCase()} case evidence`}
                </Text>
              </Center>
            )}
          </Box>
        )}
      </ScrollArea>
    </Box>
  );
}
