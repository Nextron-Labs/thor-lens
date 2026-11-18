import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useLocalStorage } from '@mantine/hooks';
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
  IconAlertTriangle,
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
  IconGavel,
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
  IconUserQuestion,
  IconUserScan,
  IconWorldDownload,
  IconX,
} from '@tabler/icons-react';
import * as api from '../api/client';
import type {
  AIAssessment,
  AnnotationCategory,
  BookmarkAnnotation,
  CaseAnnotationType,
  CaseDecision,
  CaseEvent,
  CaseEventsFilter,
  CaseEventsResponse,
  CaseLane,
  CaseLaneTotals,
  Comment,
  EventDetail,
  EventSummary,
  TagAnnotation,
} from '../api/types';
import { usePagedList } from '../hooks/usePagedList';
import { getObjectTypeColor } from '../theme';
import { getCommentDisplayText } from '../utils/annotationPresentation';
import { partitionCaseComments, type CaseTypeFilter } from '../utils/caseComments';
import { caseDecisionLabel, currentCaseDecision, isCaseDecisionComment } from '../utils/caseDecision';
import { formatEventTime, getEventTimeState } from '../utils/eventTime';
import { getThorScoreColor, THOR_SCORE_BANDS } from '../utils/thorScore';
import { AIAssessmentCards, AIVerdictBadge } from './AIAssessmentCards';
import { CaseVerdictMenu } from './CaseVerdictMenu';
import { EvidenceDisclosure } from './EvidenceDisclosure';
import './CaseView.css';

type CaseSortDirection = 'asc' | 'desc';
// A compact row per item, or a card with its narrative.
type CaseLayout = 'list' | 'cards';

// The agent run whose items the view shows (Agents, View in Case).
export interface CaseRunFilter {
  runId: string;
  // The run's scenario, which the filter names.
  label: string;
}

interface CaseViewProps {
  selectedEventId: string | null;
  // The lane shown, when the caller holds it (App keeps it in the address).
  lane?: CaseLane;
  onLaneChange?: (lane: CaseLane) => void;
  refreshVersion: number;
  onSelectEvent: (event: EventSummary) => void;
  onAnnotationsChanged?: () => void | Promise<void>;
  onOpenContextMenu?: (event: CaseEvent, position: { x: number; y: number }) => void;
  runFilter?: CaseRunFilter | null;
  onClearRunFilter?: () => void;
}

const PAGE_SIZE = 50;
// The most case events the server returns for one request.
const MAX_CASE_EVENTS_LIMIT = 200;
const UNDO_DECISION_DURATION_MS = 3000;
const ALL_ANNOTATION_TYPES: CaseAnnotationType[] = ['assessment', 'comment', 'tag', 'bookmark'];
const ALL_CATEGORIES: AnnotationCategory[] = ['human', 'agent'];
// From THOR's Warning band up, a benign AI verdict waits for the analyst.
const WARNING_SCORE = THOR_SCORE_BANDS.find(({ band }) => band === 'warning')?.min;
const BENIGN_HIGH_SCORE_HINT = `AI says benign; score ${WARNING_SCORE}+ needs your confirmation`;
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
    emptyDescription: `Unknown, low-confidence, and unclassified AI findings, and AI-benign findings scored ${WARNING_SCORE} or higher, appear here.`,
  },
  ai_cleared: {
    label: 'AI-cleared',
    emptyTitle: 'No AI-cleared findings',
    emptyDescription: `High-confidence findings below score ${WARNING_SCORE} assessed as benign by AI appear here.`,
  },
  dismissed: {
    label: 'Dismissed',
    emptyTitle: 'No dismissed findings',
    emptyDescription: 'Findings dismissed by an analyst appear here and can be restored.',
  },
};
const CONFIRMATION_COLORS: Record<string, string> = {
  malicious: 'red',
  suspicious: 'orange',
};

// Whether Needs review holds the item because a benign AI verdict on a score
// in the Warning band or higher waits for the analyst.
function awaitsBenignConfirmation(item: CaseItem): boolean {
  return item.points.some((point) => point.case_lane_reason === 'benign_high_score');
}

function BenignHighScoreBadge({ className }: { className?: string }) {
  return (
    <Badge
      className={className}
      size="sm"
      variant="light"
      color="yellow"
      leftSection={<IconUserQuestion size={11} />}
      title={BENIGN_HIGH_SCORE_HINT}
      aria-label={BENIGN_HIGH_SCORE_HINT}
    >
      Confirm benign
    </Badge>
  );
}

// The analyst's decision on an item, as its first point carries it.
function itemDecision(event: CaseEvent): { decision?: CaseDecision; dismissed: boolean; label: string } {
  const decision = currentCaseDecision(event.case_disposition);
  const dismissed = event.case_lane === 'dismissed' || decision?.disposition === 'dismissed';
  return { decision, dismissed, label: decision ? caseDecisionLabel(decision) : 'Dismissed' };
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

// The case events query without its page.
type CaseEventsQuery = Omit<CaseEventsFilter, 'limit' | 'offset'>;

// Requests limit case events of query from offset.
function fetchCaseEventsPage(query: CaseEventsQuery, limit: number, offset: number, signal: AbortSignal) {
  return api.getCaseEvents({ ...query, limit, offset }, signal);
}

function formatDayKey(event: CaseEvent): string {
  if (getEventTimeState(event) !== 'timed') return 'untimed';
  const date = new Date(event.ts);
  return Number.isNaN(date.getTime()) ? 'invalid' : date.toISOString().slice(0, 10);
}

function formatDayLabel(dayKey: string): string {
  if (dayKey === 'untimed') return 'NO TIMELINE TIME';
  if (dayKey === 'invalid') return 'INVALID TIMESTAMPS';
  const date = new Date(`${dayKey}T00:00:00Z`);
  return `${date.toLocaleDateString('en-GB', {
    day: '2-digit',
    month: 'short',
    year: 'numeric',
    timeZone: 'UTC',
  }).toUpperCase()} UTC`;
}

function formatEventClock(event: CaseEvent): string {
  if (getEventTimeState(event) !== 'timed') return '—';
  const date = new Date(event.ts);
  if (Number.isNaN(date.getTime())) return '—';
  return date.toISOString().slice(11, 16);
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

// The evidence trail of the agent comments that carry their run.
function CommentAuditTrail({
  comments,
  collapse,
  onSelectRelatedEvent,
}: {
  comments: Comment[];
  collapse: boolean;
  onSelectRelatedEvent: (event: EventDetail) => void;
}) {
  const evidenceComments = comments.filter(
    (comment) => comment.category === 'agent' && comment.provenance,
  );
  const evidenceDisclosures = evidenceComments.map((comment) => (
    <EvidenceDisclosure
      key={comment.id}
      provenance={comment.provenance}
      currentEventId={comment.event_id}
      onSelectEvent={onSelectRelatedEvent}
    />
  ));
  if (evidenceDisclosures.length === 0) return null;

  return collapse && evidenceComments.length > 1 ? (
    <details className="case-event-audit-trail">
      <summary>
        <IconChevronDown className="case-event-audit-trail-chevron" size={14} />
        <span>Audit trail ({evidenceComments.length} worker runs)</span>
      </summary>
      <Stack gap={0} mt={4}>
        {evidenceDisclosures}
      </Stack>
    </details>
  ) : <Box>{evidenceDisclosures}</Box>;
}

// One case item: the timeline points of one source record in the lane, in
// the order the view shows them. The first point leads the item.
interface CaseItem {
  key: string;
  points: CaseEvent[];
}

// The points of one source record share its host, object ID and the source
// file and line the importer recorded for it. Cases imported before source
// lines were recorded group by object ID.
function sourceRecordKey(event: CaseEvent): string {
  if (!event.object_id) return `event\u0000${event.event_id}`;
  return [
    'record',
    event.hostname || '',
    event.source_file || '',
    event.source_line ?? '',
    event.object_id,
  ].join('\u0000');
}

// Groups the loaded points into items, each where its first point is. A
// point of a later page joins the item of its record.
function groupSourceRecords(events: CaseEvent[]): CaseItem[] {
  const items = new Map<string, CaseItem>();
  for (const event of events) {
    const key = sourceRecordKey(event);
    const item = items.get(key);
    if (item) {
      item.points.push(event);
    } else {
      items.set(key, { key, points: [event] });
    }
  }
  return [...items.values()];
}

function eventTitleOf(event: CaseEvent): string {
  return event.title || event.entity || 'Untitled event';
}

function pointLabel(point: CaseEvent): string {
  return `${point.time_kind} ${formatEventTime(point, true)}`;
}

function uniqueBy<T>(values: T[], key: (value: T) => string): T[] {
  const seen = new Set<string>();
  return values.filter((value) => {
    const valueKey = key(value);
    if (seen.has(valueKey)) return false;
    seen.add(valueKey);
    return true;
  });
}

// The comments of several points, each text once: a decision on a group
// leaves the same comment on every point. A text a point repeats stays
// repeated.
function mergePointComments(lists: Comment[][]): Comment[] {
  const merged: Comment[] = [];
  const shown = new Map<string, number>();
  for (const list of lists) {
    const seen = new Map<string, number>();
    for (const comment of list) {
      const key = `${comment.category}\u0000${getCommentDisplayText(comment)}`;
      const occurrence = (seen.get(key) || 0) + 1;
      seen.set(key, occurrence);
      if (occurrence > (shown.get(key) || 0)) {
        shown.set(key, occurrence);
        merged.push(comment);
      }
    }
  }
  return merged;
}

// What a case item shows of the annotations of its points.
function itemAnnotations(
  item: CaseItem,
  typeFilter: CaseTypeFilter,
  categories: AnnotationCategory[],
) {
  const partitions = item.points.map((point) => partitionCaseComments(point, typeFilter, categories));
  // The comments that record the analyst's decisions are the item's audit
  // trail, not notes: like the lanes, they do not make it an analyst's item.
  const points = new Map(item.points.map((point) => [point.event_id, point]));
  const recordsDecision = (comment: Comment) => isCaseDecisionComment(comment, points.get(comment.event_id));
  const visible = mergePointComments(partitions.map((partition) => partition.visible));
  return {
    comments: visible.filter((comment) => !recordsDecision(comment)),
    decisionComments: visible.filter(recordsDecision),
    expandedComments: mergePointComments(partitions.map((partition) => partition.expanded))
      .filter((comment) => !recordsDecision(comment)),
    earlierAgentNotes: mergePointComments(partitions.map((partition) => partition.earlierAgentNotes)),
    assessments: item.points.flatMap((point) => visibleAssessments(point, typeFilter, categories)),
    hasStructuredAssessments: item.points.some((point) => (point.ai_assessments || []).length > 0),
    tags: uniqueBy(
      item.points.flatMap((point) => visibleTags(point, typeFilter, categories)),
      (tag) => `${tag.category}\u0000${tag.name}`,
    ),
    bookmarks: uniqueBy(
      item.points.flatMap((point) => visibleBookmarks(point, typeFilter, categories)),
      (bookmark) => `${bookmark.category}\u0000${bookmark.label}`,
    ),
  };
}

// The timeline points of an item: the time kind and time of each, which
// tell its points apart. Each point of a group opens in the inspector.
function CasePoints({
  item,
  selectedEventId,
  onSelect,
}: {
  item: CaseItem;
  selectedEventId: string | null;
  onSelect: (point: CaseEvent) => void;
}) {
  if (item.points.length === 1) {
    return (
      <Text className="case-event-points" size="xs" ff="monospace" c="dimmed">
        {pointLabel(item.points[0])}
      </Text>
    );
  }
  return (
    <Group className="case-event-points" gap={4}>
      <Text size="xs" fw={700} c="gray.3" mr={2}>
        {item.points.length} points
      </Text>
      {item.points.map((point) => (
        <Button
          key={point.event_id}
          size="compact-xs"
          variant={point.event_id === selectedEventId ? 'light' : 'subtle'}
          color="gray"
          ff="monospace"
          fw={500}
          aria-label={`Show the ${pointLabel(point)} point`}
          aria-pressed={point.event_id === selectedEventId}
          onClick={() => onSelect(point)}
        >
          {pointLabel(point)}
        </Button>
      ))}
    </Group>
  );
}

// The analyst's decisions on one case item: every place that offers one
// renders these controls. A dismissed item offers Restore; any other the
// Verdict menu, which also withdraws a confirmation.
function CaseEventActions({
  title,
  decision,
  dismissed,
  busy,
  disabled,
  onDecide,
  onRestore,
}: {
  // The item's title, in the controls' labels.
  title: string;
  // The item's current decision, if it has one.
  decision?: CaseDecision;
  dismissed: boolean;
  // A decision on this item is being saved.
  busy: boolean;
  // A decision on this or another item is being saved.
  disabled: boolean;
  // Resolves to whether the decision was saved.
  onDecide: (decision: CaseDecision) => Promise<boolean>;
  // Ends the current decision.
  onRestore: () => void;
}) {
  const [otherReasonOpen, setOtherReasonOpen] = useState(false);
  const [otherReasonNote, setOtherReasonNote] = useState('');

  return (
    <>
      {dismissed ? (
        <Tooltip label="Restore to case">
          <Button
            size="compact-xs"
            variant="subtle"
            color="gray"
            leftSection={busy ? <Loader size={12} /> : <IconRestore size={14} />}
            aria-label={`Restore ${title} to case`}
            disabled={disabled}
            onClick={onRestore}
          >
            Restore
          </Button>
        </Tooltip>
      ) : (
        <CaseVerdictMenu
          decision={decision}
          position="bottom-end"
          withinPortal
          onChange={(next) => {
            if (!next) onRestore();
            else if (next.disposition === 'dismissed' && next.reason === 'other') setOtherReasonOpen(true);
            else void onDecide(next);
          }}
        >
          {(buttonRef) => (
            <Tooltip label={decision ? caseDecisionLabel(decision) : 'Confirm or dismiss'}>
              <Button
                ref={buttonRef}
                size="compact-xs"
                variant={decision ? 'light' : 'subtle'}
                color={decision ? CONFIRMATION_COLORS[decision.reason] || 'gray' : 'gray'}
                px={7}
                aria-label={decision ? `Verdict on ${title}: ${caseDecisionLabel(decision)}` : `Verdict on ${title}`}
                disabled={disabled}
              >
                {busy ? <Loader size={13} /> : <IconGavel size={16} />}
              </Button>
            </Tooltip>
          )}
        </CaseVerdictMenu>
      )}

      <Modal
        opened={otherReasonOpen}
        onClose={() => {
          if (disabled) return;
          setOtherReasonOpen(false);
          setOtherReasonNote('');
        }}
        closeOnClickOutside={!disabled}
        closeOnEscape={!disabled}
        title="Dismiss as Other"
        centered
        size="sm"
      >
        <Stack gap="sm">
          <Text size="sm" c="dimmed">
            Add an optional note explaining why this event is not part of the case.
          </Text>
          <Textarea
            label="Analyst note"
            placeholder="Reason for dismissing this event…"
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
              disabled={disabled}
              onClick={() => {
                setOtherReasonOpen(false);
                setOtherReasonNote('');
              }}
            >
              Cancel
            </Button>
            <Button
              color="forensicBlue"
              leftSection={<IconEyeOff size={14} />}
              loading={otherReasonOpen && busy}
              disabled={disabled}
              onClick={() => {
                const note = otherReasonNote;
                void onDecide({ disposition: 'dismissed', reason: 'other', note }).then((saved) => {
                  if (!saved) return;
                  setOtherReasonOpen(false);
                  setOtherReasonNote('');
                });
              }}
            >
              Dismiss
            </Button>
          </Group>
        </Stack>
      </Modal>
    </>
  );
}

// The points of a group in a menu, each to open in the inspector.
function CasePointsMenu({
  item,
  title,
  onSelect,
}: {
  item: CaseItem;
  title: string;
  onSelect: (point: CaseEvent) => void;
}) {
  return (
    <Menu shadow="md" position="bottom-end">
      <Menu.Target>
        <Button
          size="compact-xs"
          variant="light"
          color="gray"
          aria-label={`Show the ${item.points.length} points of ${title}`}
        >
          {item.points.length} points
        </Button>
      </Menu.Target>
      <Menu.Dropdown>
        <Menu.Label>Timeline points</Menu.Label>
        {item.points.map((point) => (
          <Menu.Item key={point.event_id} ff="monospace" onClick={() => onSelect(point)}>
            {pointLabel(point)}
          </Menu.Item>
        ))}
      </Menu.Dropdown>
    </Menu>
  );
}

// One dense row per case item: time, score, object type, title, verdicts
// and the decisions.
function CaseEventRow({
  item,
  selectedEventId,
  actionBusy,
  actionDisabled,
  typeFilter,
  categories,
  onSelect,
  onDecide,
  onRestore,
  onOpenContextMenu,
}: {
  item: CaseItem;
  selectedEventId: string | null;
  actionBusy: boolean;
  actionDisabled: boolean;
  typeFilter: CaseTypeFilter;
  categories: AnnotationCategory[];
  onSelect: (point: CaseEvent) => void;
  onDecide: (decision: CaseDecision) => Promise<boolean>;
  onRestore: () => void;
  onOpenContextMenu?: (position: { x: number; y: number }) => void;
}) {
  const event = item.points[0];
  const { comments, assessments, tags, bookmarks } = itemAnnotations(item, typeFilter, categories);
  const selected = item.points.some((point) => point.event_id === selectedEventId);
  const objectTypeColor = getObjectTypeColor(event.object_type);
  const TypeIcon = getObjectTypeIcon(event.object_type);
  const eventTitle = eventTitleOf(event);
  const { decision, dismissed: isDismissed, label: decisionLabel } = itemDecision(event);
  const annotations = [...comments, ...tags, ...bookmarks];
  const analystMarked = annotations.some((annotation) => annotation.category === 'human');
  // Earlier agents left comments, tags and bookmarks without a verdict.
  const unclassifiedAINotes = assessments.length === 0
    && annotations.some((annotation) => annotation.category === 'agent');

  return (
    <Box
      className={`case-item case-event-row${selected ? ' case-event-row--selected' : ''}${isDismissed ? ' case-event-row--dismissed' : ''}`}
      style={{ '--case-type-color': objectTypeColor } as React.CSSProperties}
      onContextMenu={(contextMenuEvent) => {
        if (!onOpenContextMenu) return;
        contextMenuEvent.preventDefault();
        onOpenContextMenu({ x: contextMenuEvent.clientX, y: contextMenuEvent.clientY });
      }}
    >
      <Text className="case-event-row-time" size="xs" ff="monospace" c="dimmed">
        {formatEventClock(event)}
      </Text>
      <Box className="case-event-row-score">
        {event.score > 0 ? (
          <Badge size="sm" variant="filled" color={getThorScoreColor(event.score, 'token')}>
            {Math.round(event.score)}
          </Badge>
        ) : null}
      </Box>
      <UnstyledButton
        className="case-event-row-main"
        onClick={() => onSelect(event)}
        aria-label={`Open case event ${eventTitle}`}
        aria-pressed={selected}
      >
        <TypeIcon size={15} stroke={1.8} color={objectTypeColor} aria-hidden="true" style={{ flexShrink: 0 }} />
        <Text
          className="case-event-row-type"
          size="xs"
          fw={800}
          tt="uppercase"
          truncate
          title={event.object_type}
          style={{ color: objectTypeColor }}
        >
          {event.object_type}
        </Text>
        <Text className="case-event-row-title" size="sm" fw={650} truncate title={eventTitle}>
          {eventTitle}
        </Text>
        {event.entity && event.entity !== eventTitle ? (
          <Text className="case-event-row-entity" size="xs" ff="monospace" c="dimmed" truncate title={event.entity}>
            {event.entity}
          </Text>
        ) : null}
      </UnstyledButton>
      <Box className="case-event-row-points">
        {item.points.length > 1 ? (
          <CasePointsMenu item={item} title={eventTitle} onSelect={onSelect} />
        ) : null}
      </Box>
      <Group className="case-event-row-verdicts" gap={4} wrap="nowrap">
        {isDismissed ? (
          <Badge
            className="case-event-row-verdict"
            size="sm"
            variant="light"
            color="gray"
            leftSection={<IconEyeOff size={11} />}
            title={event.case_disposition?.note || undefined}
          >
            {decisionLabel}
          </Badge>
        ) : (
          <>
            {decision ? (
              <Badge
                className="case-event-row-verdict"
                size="sm"
                variant="light"
                color={CONFIRMATION_COLORS[decision.reason] || 'gray'}
                leftSection={<IconAlertTriangle size={11} />}
                title={decision.note || undefined}
                // The analyst's verdict reads in full; the AI verdict gives way.
                style={{ flexShrink: 0 }}
              >
                {decisionLabel}
              </Badge>
            ) : null}
            <AIVerdictBadge className="case-event-row-verdict" assessments={assessments} />
            {!decision && awaitsBenignConfirmation(item) ? (
              <BenignHighScoreBadge className="case-event-row-verdict" />
            ) : null}
            {unclassifiedAINotes ? (
              <Badge
                className="case-event-row-verdict"
                size="sm"
                variant="light"
                color="gray"
                leftSection={<IconRobot size={11} />}
              >
                AI notes
              </Badge>
            ) : null}
            {analystMarked && !decision ? (
              <Badge
                className="case-event-row-verdict"
                size="sm"
                variant="light"
                color="forensicGreen"
                leftSection={<IconUser size={11} />}
              >
                Analyst
              </Badge>
            ) : null}
          </>
        )}
      </Group>
      <Box className="case-event-row-actions">
        <CaseEventActions
          title={eventTitle}
          decision={decision}
          dismissed={isDismissed}
          busy={actionBusy}
          disabled={actionDisabled}
          onDecide={onDecide}
          onRestore={onRestore}
        />
      </Box>
    </Box>
  );
}

function CaseEventCard({
  item,
  selectedEventId,
  actionBusy,
  actionDisabled,
  typeFilter,
  categories,
  onSelect,
  onSelectRelatedEvent,
  onDecide,
  onRestore,
  onOpenContextMenu,
}: {
  item: CaseItem;
  selectedEventId: string | null;
  actionBusy: boolean;
  actionDisabled: boolean;
  typeFilter: CaseTypeFilter;
  categories: AnnotationCategory[];
  onSelect: (point: CaseEvent) => void;
  onSelectRelatedEvent: (event: EventDetail) => void;
  onDecide: (decision: CaseDecision) => Promise<boolean>;
  onRestore: () => void;
  onOpenContextMenu?: (position: { x: number; y: number }) => void;
}) {
  const event = item.points[0];
  const {
    comments,
    decisionComments,
    expandedComments,
    earlierAgentNotes,
    assessments,
    hasStructuredAssessments,
    tags,
    bookmarks,
  } = itemAnnotations(item, typeFilter, categories);
  const selected = item.points.some((point) => point.event_id === selectedEventId);
  const objectTypeColor = getObjectTypeColor(event.object_type);
  const eventTitle = eventTitleOf(event);
  const { decision, dismissed: isDismissed, label: decisionLabel } = itemDecision(event);
  const hasNarrative = expandedComments.length > 0
    || decisionComments.length > 0
    || assessments.length > 0
    || earlierAgentNotes.length > 0;
  // One side each: a `border` shorthand would reset the left accent whenever
  // the selection changes it.
  const frameBorder = `1px solid ${selected ? objectTypeColor : 'var(--mantine-color-dark-5)'}`;

  return (
    <Box
      className={`case-item case-event-card${isDismissed ? ' case-event-card--dismissed' : ''}`}
      onContextMenu={(contextMenuEvent) => {
        if (!onOpenContextMenu) return;
        contextMenuEvent.preventDefault();
        onOpenContextMenu({ x: contextMenuEvent.clientX, y: contextMenuEvent.clientY });
      }}
      style={{
        position: 'relative',
        overflow: 'hidden',
        borderTop: frameBorder,
        borderRight: frameBorder,
        borderBottom: frameBorder,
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
          onClick={() => onSelect(event)}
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
              {event.entity && event.entity !== eventTitle ? (
                <Text size="xs" ff="monospace" c="dimmed" truncate title={event.entity}>
                  {event.entity}
                </Text>
              ) : null}
            </Stack>
          </Group>
        </UnstyledButton>
        <Group gap="xs" wrap="nowrap" style={{ flexShrink: 0 }}>
          {event.score > 0 && (
            <Badge size="sm" variant="filled" color={getThorScoreColor(event.score, 'token')}>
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
          <CaseEventActions
            title={eventTitle}
            decision={decision}
            dismissed={isDismissed}
            busy={actionBusy}
            disabled={actionDisabled}
            onDecide={onDecide}
            onRestore={onRestore}
          />
        </Group>
      </Group>

      <CasePoints item={item} selectedEventId={selectedEventId} onSelect={onSelect} />

      {(isDismissed || decision) && (
        <Group
          className={`case-event-disposition${isDismissed ? '' : ' case-event-disposition--confirmed'}`}
          gap="xs"
          wrap="nowrap"
        >
          {isDismissed ? <IconEyeOff size={15} /> : <IconAlertTriangle size={15} />}
          <Text size="xs" fw={700}>
            {decisionLabel}
          </Text>
          {event.case_disposition?.note && (
            <Text size="xs" c="dimmed" truncate title={event.case_disposition.note}>
              {event.case_disposition.note}
            </Text>
          )}
        </Group>
      )}

      {!isDismissed && !decision && awaitsBenignConfirmation(item) ? (
        <Group className="case-event-disposition case-event-disposition--review" gap="xs" wrap="nowrap">
          <IconUserQuestion size={15} style={{ flexShrink: 0 }} />
          <Text size="xs" fw={700} style={{ flexShrink: 0 }}>
            Confirm benign
          </Text>
          <Text size="xs" c="dimmed" truncate title={BENIGN_HIGH_SCORE_HINT}>
            {BENIGN_HIGH_SCORE_HINT}
          </Text>
        </Group>
      ) : null}

      {hasNarrative ? (
        <Box className="case-event-content">
          <Stack className="case-event-narrative" gap="xs">
            <AIAssessmentCards
              assessments={assessments}
              currentEventId={event.event_id}
              onSelectEvent={onSelectRelatedEvent}
              collapseProvenance
            />
            {expandedComments.map((comment) => (
              <CommentBlock key={comment.id} comment={comment} />
            ))}
            {decisionComments.length > 0 && (
              <Stack gap={2}>
                {decisionComments.map((comment) => (
                  <Group key={comment.id} gap={6} wrap="nowrap" align="flex-start">
                    <IconGavel size={13} color="var(--mantine-color-dark-2)" style={{ flexShrink: 0, marginTop: 2 }} />
                    <Text
                      className="case-event-decision-comment"
                      size="xs"
                      c="dimmed"
                      style={{ overflowWrap: 'anywhere' }}
                    >
                      {getCommentDisplayText(comment)}
                    </Text>
                  </Group>
                ))}
              </Stack>
            )}
            <EarlierAINotes comments={earlierAgentNotes} />
            <CommentAuditTrail
              comments={comments}
              collapse={typeFilter !== 'comment' && hasStructuredAssessments}
              onSelectRelatedEvent={onSelectRelatedEvent}
            />
          </Stack>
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

// Makes one decision on each point with its own request, in order, and
// keeps going past a refusal: the points are independent.
async function decideEach(eventIds: string[], decide: (eventId: string) => Promise<void>) {
  const saved: string[] = [];
  let failure: unknown = null;
  for (const eventId of eventIds) {
    try {
      await decide(eventId);
      saved.push(eventId);
    } catch (decisionFailure) {
      failure ??= decisionFailure;
    }
  }
  return { saved, failure };
}

function decisionError(
  failure: unknown,
  failed: number,
  total: number,
  verb: 'dismissed' | 'confirmed' | 'restored',
): string {
  const message = failure instanceof Error ? failure.message : `Failed to save the case decision`;
  return total === 1 ? message : `${failed} of ${total} timeline points could not be ${verb}: ${message}`;
}

// The lane a decision puts an event in.
const decidedLane = (decision: CaseDecision): CaseLane => (
  decision.disposition === 'dismissed' ? 'dismissed' : 'actionable'
);

// A point of the last decision and the decision it had before, which Undo
// returns to; none means Undo restores it.
interface DecidedPoint {
  eventId: string;
  previous?: CaseDecision;
}

export function CaseView({
  selectedEventId,
  lane: controlledLane,
  onLaneChange,
  refreshVersion,
  onSelectEvent,
  onAnnotationsChanged,
  onOpenContextMenu,
  runFilter = null,
  onClearRunFilter,
}: CaseViewProps) {
  const [typeFilter, setTypeFilter] = useState<CaseTypeFilter>('all');
  const [ownLane, setOwnLane] = useState<CaseLane>('actionable');
  const lane = controlledLane ?? ownLane;
  const setLane = onLaneChange ?? setOwnLane;
  const [sortDirection, setSortDirection] = useState<CaseSortDirection>('desc');
  const [categories, setCategories] = useState<AnnotationCategory[]>(ALL_CATEGORIES);
  // Each viewer's choice, for every case.
  const [storedLayout, setLayout] = useLocalStorage<CaseLayout>({
    key: 'thor-lens:case-view-layout:v1',
    defaultValue: 'list',
    getInitialValueInEffect: false,
  });
  const layout: CaseLayout = storedLayout === 'cards' ? 'cards' : 'list';
  const {
    items: events,
    hasMore,
    loading,
    loadingMore,
    error,
    load: loadCards,
    reload: reloadCards,
    loadMore: loadMoreCards,
    updateItems: updateCards,
    clear: clearCards,
    cancel: cancelCardRequests,
  } = usePagedList<CaseEventsQuery, CaseEvent, CaseEventsResponse>({
    fetchPage: fetchCaseEventsPage,
    pageSize: PAGE_SIZE,
    maxLimit: MAX_CASE_EVENTS_LIMIT,
  });
  const [total, setTotal] = useState(0);
  const [laneTotals, setLaneTotals] = useState<CaseLaneTotals>(EMPTY_LANE_TOTALS);
  const [actionError, setActionError] = useState<string | null>(null);
  const [exportError, setExportError] = useState<string | null>(null);
  const [exportingFormat, setExportingFormat] = useState<'csv' | 'html' | null>(null);
  // The item a decision is being saved for.
  const [actionKey, setActionKey] = useState<string | null>(null);
  // The points of the last decision, which Undo returns to their earlier ones.
  const [undoDecision, setUndoDecision] = useState<{
    key: string;
    points: DecidedPoint[];
    title: string;
    label: string;
  } | null>(null);
  const [retryVersion, setRetryVersion] = useState(0);

  const exportCurrentView = async (format: 'csv' | 'html') => {
    if (exportingFormat) return;
    setExportingFormat(format);
    setExportError(null);
    try {
      await api.downloadCaseExport(format, {
        types: queryTypes,
        categories,
        lane,
        runId,
        sortDirection,
      });
    } catch (exportFailure: unknown) {
      setExportError(exportFailure instanceof Error
        ? exportFailure.message
        : 'The case export could not be downloaded.');
    } finally {
      setExportingFormat(null);
    }
  };
  const viewportRef = useRef<HTMLDivElement>(null);
  const actionKeyRef = useRef<string | null>(null);
  const displayedDatasetKeyRef = useRef<string | null>(null);

  const queryTypes = useMemo(
    () => typeFilter === 'all' ? ALL_ANNOTATION_TYPES : [typeFilter],
    [typeFilter],
  );
  const runId = runFilter?.runId;
  const datasetKey = `${queryTypes.join(',')}|${categories.join(',')}|${lane}|${sortDirection}|${runId ?? ''}`;
  const datasetKeyRef = useRef(datasetKey);
  datasetKeyRef.current = datasetKey;
  const filterKey = `${datasetKey}|${refreshVersion}|${retryVersion}`;
  const caseQuery = useMemo<CaseEventsQuery>(
    () => ({ types: queryTypes, categories, lane, runId, sortDirection }),
    [categories, lane, queryTypes, runId, sortDirection],
  );

  // Shows the totals of a case events answer.
  const showTotals = useCallback((data: CaseEventsResponse) => {
    setTotal(data.total || 0);
    setLaneTotals(responseLaneTotals(
      data.lane_totals,
      lane,
      data.total || 0,
      data.dismissed_total || 0,
    ));
  }, [lane]);

  useEffect(() => {
    if (displayedDatasetKeyRef.current !== datasetKey) {
      displayedDatasetKeyRef.current = null;
      clearCards(true);
      setTotal(0);
    }

    if (categories.length === 0) {
      clearCards(false);
      setTotal(0);
      setLaneTotals(EMPTY_LANE_TOTALS);
      displayedDatasetKeyRef.current = datasetKey;
      return;
    }

    // A decision, an annotation change or Refresh reloads the shown cards: as
    // many as are loaded, so the analyst keeps their place. A new query starts
    // with the first page.
    const request = {
      fallbackError: 'Failed to load case events',
      onAnswer: (data: CaseEventsResponse) => {
        showTotals(data);
        displayedDatasetKeyRef.current = datasetKey;
      },
    };
    if (displayedDatasetKeyRef.current === datasetKey) {
      void reloadCards(caseQuery, request);
    } else {
      void loadCards(caseQuery, request);
    }
    // filterKey captures the complete serialized query and explicit refreshes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [filterKey]);

  const loadMore = useCallback(() => loadMoreCards(caseQuery, {
    fallbackError: 'Failed to load more case events',
    onAnswer: showTotals,
  }), [caseQuery, loadMoreCards, showTotals]);

  const beginAction = useCallback((key: string) => {
    if (actionKeyRef.current !== null) return false;
    actionKeyRef.current = key;
    setActionKey(key);
    setActionError(null);
    return true;
  }, []);

  const finishAction = useCallback((key: string) => {
    if (actionKeyRef.current !== key) return;
    actionKeyRef.current = null;
    setActionKey(null);
  }, []);

  const refreshAfterAction = useCallback(() => {
    cancelCardRequests();
    setRetryVersion((current) => current + 1);
  }, [cancelCardRequests]);

  const notifyAnnotationsChanged = useCallback(() => {
    void Promise.resolve(onAnnotationsChanged?.()).catch((notificationError: unknown) => {
      console.error('Failed to refresh annotations after case decision:', notificationError);
    });
  }, [onAnnotationsChanged]);

  // Confirms or dismisses every point of an item, each with its own request.
  // The points the server refuses stay as they were and are reported; Undo
  // returns the others to the decision each had before.
  const decideItem = useCallback(async (item: CaseItem, decision: CaseDecision) => {
    if (!beginAction(item.key)) return false;
    const actionDatasetKey = datasetKeyRef.current;
    const previous = new Map(item.points.map((point) => [
      point.event_id,
      currentCaseDecision(point.case_disposition),
    ]));
    const eventIds = item.points.map((point) => point.event_id);
    try {
      const { saved, failure } = await decideEach(
        eventIds,
        (eventId) => api.setCaseDisposition(eventId, decision),
      );
      if (saved.length > 0) {
        const decided = new Set(saved);
        if (datasetKeyRef.current === actionDatasetKey && decidedLane(decision) !== lane) {
          updateCards((current) => current.filter((event) => !decided.has(event.event_id)));
          setTotal((current) => Math.max(0, current - saved.length));
        }
        setUndoDecision({
          key: item.key,
          points: saved.map((eventId) => ({ eventId, previous: previous.get(eventId) })),
          title: eventTitleOf(item.points[0]),
          label: decision.disposition === 'dismissed' ? 'Dismissed' : caseDecisionLabel(decision),
        });
        notifyAnnotationsChanged();
        refreshAfterAction();
      }
      if (failure) {
        setActionError(decisionError(failure, eventIds.length - saved.length, eventIds.length, decision.disposition));
      }
      return !failure;
    } finally {
      finishAction(item.key);
    }
  }, [beginAction, finishAction, lane, notifyAnnotationsChanged, refreshAfterAction, updateCards]);

  // Restores the points of an item (Restore, Withdraw confirmation) or
  // returns those of the last decision to their earlier decisions (Undo).
  const revertPoints = useCallback(async (key: string, points: DecidedPoint[]) => {
    if (!beginAction(key)) return false;
    const actionDatasetKey = datasetKeyRef.current;
    const removeFromCurrentView = lane === 'dismissed';
    const previous = new Map(points.map((point) => [point.eventId, point.previous]));
    try {
      const { saved, failure } = await decideEach(points.map((point) => point.eventId), (eventId) => {
        const earlier = previous.get(eventId);
        return earlier ? api.setCaseDisposition(eventId, earlier) : api.restoreCaseEvent(eventId);
      });
      if (saved.length > 0) {
        const restored = new Set(saved);
        setUndoDecision((current) => {
          const left = current?.points.filter((point) => !restored.has(point.eventId));
          if (!current || !left || left.length === current.points.length) return current;
          return left.length > 0 ? { ...current, points: left } : null;
        });
        if (datasetKeyRef.current === actionDatasetKey && removeFromCurrentView) {
          updateCards((current) => current.filter((event) => !restored.has(event.event_id)));
          setTotal((current) => Math.max(0, current - saved.length));
        }
        notifyAnnotationsChanged();
        refreshAfterAction();
      }
      if (failure) {
        setActionError(decisionError(failure, points.length - saved.length, points.length, 'restored'));
      }
      return !failure;
    } finally {
      finishAction(key);
    }
  }, [beginAction, finishAction, lane, notifyAnnotationsChanged, refreshAfterAction, updateCards]);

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
    if (!undoDecision) return;
    const timeout = window.setTimeout(() => {
      setUndoDecision((current) => current === undoDecision ? null : current);
    }, UNDO_DECISION_DURATION_MS);
    return () => window.clearTimeout(timeout);
  }, [undoDecision]);

  // The items by the day of their first point.
  const groupedItems = useMemo(() => {
    const groups: Array<{ dayKey: string; items: CaseItem[] }> = [];
    for (const item of groupSourceRecords(events)) {
      const dayKey = formatDayKey(item.points[0]);
      const lastGroup = groups[groups.length - 1];
      if (!lastGroup || lastGroup.dayKey !== dayKey) {
        groups.push({ dayKey, items: [item] });
      } else {
        lastGroup.items.push(item);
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
    clearCards(true);
    viewportRef.current?.scrollTo({ top: 0 });
    setTotal(0);
    setSortDirection((current) => current === 'desc' ? 'asc' : 'desc');
  };

  return (
    <Box
      style={{
        display: 'flex',
        flex: 1,
        minHeight: 0,
        // The toolbar's controls must not widen the view past a narrow screen.
        minWidth: 0,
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
        <Group gap="sm" maw="100%" miw={0}>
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
              leftSection={<IconUser size={14} />}
              onClick={() => toggleCategory('human')}
              aria-pressed={categories.includes('human')}
            >
              Human
            </Button>
            <Button
              variant={categories.includes('agent') ? 'light' : 'subtle'}
              color="forensicBlue"
              leftSection={<IconRobot size={14} />}
              onClick={() => toggleCategory('agent')}
              aria-pressed={categories.includes('agent')}
            >
              AI
            </Button>
          </Group>
          <Box className="case-view-lanes">
            <SegmentedControl
              size="xs"
              value={lane}
              onChange={(value) => {
                const nextLane = value as CaseLane;
                if (nextLane === lane) return;
                clearCards(true);
                setTotal(0);
                setLane(nextLane);
              }}
              data={(Object.keys(CASE_LANE_DETAILS) as CaseLane[]).map((caseLane) => ({
                value: caseLane,
                label: `${CASE_LANE_DETAILS[caseLane].label} (${laneTotals[caseLane].toLocaleString()})`,
              }))}
              aria-label="Case assessment lane"
            />
          </Box>
        </Group>

        <Group gap="sm">
          <SegmentedControl
            size="xs"
            value={layout}
            onChange={(value) => setLayout(value as CaseLayout)}
            data={[
              { value: 'list', label: 'List' },
              { value: 'cards', label: 'Cards' },
            ]}
            aria-label="Case item layout"
          />
          <Text size="xs" c="dimmed" ff="monospace">
            {loading && events.length === 0 ? 'Loading…' : `${total.toLocaleString()} timeline point${total === 1 ? '' : 's'}`}
          </Text>
          <Tooltip label={sortDirection === 'desc' ? 'Show oldest first' : 'Show newest first'}>
            <Button
              variant="subtle"
              color="gray"
              size="xs"
              px="xs"
              rightSection={sortDirection === 'desc'
                ? <IconArrowDown size={14} />
                : <IconArrowUp size={14} />}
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
                size="xs"
                leftSection={<IconDownload size={14} />}
                rightSection={<IconChevronDown size={12} />}
                loading={exportingFormat !== null}
                disabled={categories.length === 0 || exportingFormat !== null}
                aria-busy={exportingFormat !== null}
              >
                {exportingFormat ? 'Exporting…' : 'Export'}
              </Button>
            </Menu.Target>
            <Menu.Dropdown>
              <Menu.Label>Current case view</Menu.Label>
              <Menu.Item
                leftSection={<IconFileTypeCsv size={16} />}
                disabled={exportingFormat !== null}
                onClick={() => void exportCurrentView('csv')}
              >
                {exportingFormat === 'csv' ? 'Exporting CSV…' : 'Export CSV'}
              </Menu.Item>
              <Menu.Item
                leftSection={<IconFileTypeHtml size={16} />}
                disabled={exportingFormat !== null}
                onClick={() => void exportCurrentView('html')}
              >
                {exportingFormat === 'html' ? 'Exporting HTML report…' : 'Export HTML Report'}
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

      {runFilter ? (
        <Group
          role="status"
          aria-label="Agent run filter"
          justify="space-between"
          gap="xs"
          px="md"
          py={6}
          wrap="nowrap"
          style={{
            flexShrink: 0,
            borderBottom: '1px solid var(--mantine-color-dark-5)',
            background: 'var(--mantine-color-forensicBlue-light)',
          }}
        >
          <Group gap={6} wrap="nowrap" miw={0}>
            <IconRobot size={14} style={{ flexShrink: 0 }} />
            <Text size="xs" fw={600} truncate title={`${runFilter.label} · ${runFilter.runId}`}>
              {`Agent run: ${runFilter.label}`}
            </Text>
            {/* Runs of one scenario share its name; the ID tells them apart. */}
            <Text size="xs" c="dimmed" ff="monospace" truncate visibleFrom="sm">
              {runFilter.runId}
            </Text>
          </Group>
          <Button
            size="compact-xs"
            variant="subtle"
            color="gray"
            leftSection={<IconX size={12} />}
            onClick={onClearRunFilter}
            style={{ flexShrink: 0 }}
          >
            Show all items
          </Button>
        </Group>
      ) : null}

      {exportError ? (
        <Alert color="red" variant="light" icon={<IconAlertCircle size={16} />} role="alert">
          The current case view could not be exported. {exportError}
        </Alert>
      ) : null}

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

      {undoDecision && lane !== 'dismissed' && (
        <Alert
          mx="sm"
          mt="sm"
          color="gray"
          variant="light"
          icon={undoDecision.label === 'Dismissed' ? <IconEyeOff size={16} /> : <IconAlertTriangle size={16} />}
          title={undoDecision.label}
          withCloseButton
          onClose={() => setUndoDecision(null)}
        >
          <Group justify="space-between" gap="sm">
            <Text size="xs" truncate>
              {undoDecision.points.length === 1
                ? undoDecision.title
                : `${undoDecision.title} · ${undoDecision.points.length} points`}
            </Text>
            <Button
              size="compact-xs"
              variant="light"
              color="forensicBlue"
              leftSection={actionKey === undoDecision.key
                ? <Loader size={12} />
                : <IconRestore size={13} />}
              disabled={actionKey !== null}
              onClick={() => void revertPoints(undoDecision.key, undoDecision.points)}
            >
              Undo
            </Button>
          </Group>
        </Alert>
      )}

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
          <Box
            className={layout === 'list' ? 'case-event-list' : undefined}
            px={{ base: layout === 'list' ? 'xs' : 'sm', sm: 'lg' }}
            py={layout === 'list' ? 'sm' : 'md'}
            maw={1180}
            mx="auto"
          >
            {layout === 'list' ? groupedItems.map((group) => (
              <Box component="section" key={group.dayKey} mb="sm">
                <Text className="case-event-list-day" size="xs" fw={700} ff="monospace" c="gray.1">
                  {formatDayLabel(group.dayKey)}
                </Text>
                {group.items.map((item) => (
                  <CaseEventRow
                    key={item.key}
                    item={item}
                    selectedEventId={selectedEventId}
                    actionBusy={actionKey === item.key}
                    actionDisabled={actionKey !== null}
                    typeFilter={typeFilter}
                    categories={categories}
                    onSelect={onSelectEvent}
                    onDecide={(decision) => decideItem(item, decision)}
                    onRestore={() => void revertPoints(
                      item.key,
                      item.points.map((point) => ({ eventId: point.event_id })),
                    )}
                    onOpenContextMenu={onOpenContextMenu
                      ? (position) => onOpenContextMenu(item.points[0], position)
                      : undefined}
                  />
                ))}
              </Box>
            )) : groupedItems.map((group) => (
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

                {group.items.map((item, index) => {
                  const event = item.points[0];
                  const objectTypeColor = getObjectTypeColor(event.object_type);
                  return (
                    <Box
                    key={item.key}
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
                          bottom: index === group.items.length - 1 ? -20 : 0,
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
                        item={item}
                        selectedEventId={selectedEventId}
                        actionBusy={actionKey === item.key}
                        actionDisabled={actionKey !== null}
                        typeFilter={typeFilter}
                        categories={categories}
                        onSelect={onSelectEvent}
                        onSelectRelatedEvent={onSelectEvent}
                        onDecide={(decision) => decideItem(item, decision)}
                        onRestore={() => void revertPoints(
                          item.key,
                          item.points.map((point) => ({ eventId: point.event_id })),
                        )}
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
