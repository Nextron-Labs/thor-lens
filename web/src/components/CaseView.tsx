import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useLocalStorage } from '@mantine/hooks';
import {
  Alert,
  Badge,
  Box,
  Button,
  Center,
  Checkbox,
  Group,
  Loader,
  Menu,
  Modal,
  NativeSelect,
  ScrollArea,
  SegmentedControl,
  Stack,
  Text,
  Textarea,
  TextInput,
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
  IconSearch,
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
  CaseDispositionDecision,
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
import { useCaseKeyboard } from '../hooks/useCaseKeyboard';
import { usePagedList } from '../hooks/usePagedList';
import { getObjectTypeColor } from '../theme';
import { getCommentDisplayText } from '../utils/annotationPresentation';
import { partitionCaseComments, type CaseTypeFilter } from '../utils/caseComments';
import {
  CASE_CONFIRMATIONS,
  CASE_DISMISSAL_REASONS,
  caseDecisionLabel,
  currentCaseDecision,
  isCaseDecisionComment,
  sameCaseDecision,
} from '../utils/caseDecision';
import { formatEventTime, getEventTimeState } from '../utils/eventTime';
import {
  getThorScoreBand,
  getThorScoreColor,
  THOR_SCORE_BAND_LABELS,
  THOR_SCORE_BANDS,
  THOR_SCORE_LEGEND,
} from '../utils/thorScore';
import { AIAssessmentCards, AIVerdictBadge } from './AIAssessmentCards';
import { CaseVerdictMenu } from './CaseVerdictMenu';
import { EvidenceDisclosure } from './EvidenceDisclosure';
import './CaseView.css';

type CaseSortDirection = 'asc' | 'desc';
type CaseSortBy = 'time' | 'score';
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
  // j and k move the selection through the items; without it they select as
  // a click does. App passes one that adds no history entry for each key.
  onMoveToEvent?: (event: EventSummary) => void;
  onAnnotationsChanged?: () => void | Promise<void>;
  onOpenContextMenu?: (event: CaseEvent, position: { x: number; y: number }) => void;
  runFilter?: CaseRunFilter | null;
  onClearRunFilter?: () => void;
}

const PAGE_SIZE = 50;
// The most case events the server returns for one request.
const MAX_CASE_EVENTS_LIMIT = 200;
const UNDO_DECISION_DURATION_MS = 3000;
// The most items one decision covers: as many events as the server decides
// in one request (maxCaseDispositionEvents).
const MAX_DECISION_ITEMS = 500;
const SEARCH_DEBOUNCE_MS = 300;
const ALL_ANNOTATION_TYPES: CaseAnnotationType[] = ['assessment', 'comment', 'tag', 'bookmark'];
const ALL_CATEGORIES: AnnotationCategory[] = ['human', 'agent'];
// From THOR's Warning band up, a benign AI verdict waits for the analyst.
const WARNING_SCORE = THOR_SCORE_BANDS.find(({ band }) => band === 'warning')?.min;
const BENIGN_HIGH_SCORE_HINT = `AI says benign; score ${WARNING_SCORE}+ needs your confirmation`;
// The score filter: any score, or THOR's Notice, Warning or Alert band and up.
const MIN_SCORE_OPTIONS = [
  { value: '0', label: 'Any score' },
  ...THOR_SCORE_BANDS
    .filter(({ band }) => band === 'notice' || band === 'warning' || band === 'alert')
    .map(({ label, min }) => ({ value: String(min), label: `${label} ${min}+` })),
];
// The verdicts in the order of the Verdict menu, which the number keys follow.
const CASE_VERDICTS: CaseDecision[] = [
  ...CASE_CONFIRMATIONS.map(({ value }) => ({ disposition: 'confirmed' as const, reason: value })),
  ...CASE_DISMISSAL_REASONS.map(({ value }) => ({ disposition: 'dismissed' as const, reason: value })),
];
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
  onDecide,
  onRestore,
  onAskNote,
}: {
  // The item's title, in the controls' labels.
  title: string;
  // The item's current decision, if it has one.
  decision?: CaseDecision;
  dismissed: boolean;
  // A decision on this item is being saved.
  busy: boolean;
  onDecide: (decision: CaseDecision) => void;
  // Ends the current decision.
  onRestore: () => void;
  // Dismiss as Other, which asks for a note first.
  onAskNote: () => void;
}) {
  return dismissed ? (
    <Tooltip label="Restore to case">
      <Button
        size="compact-xs"
        variant="subtle"
        color="gray"
        leftSection={busy ? <Loader size={12} /> : <IconRestore size={14} />}
        aria-label={`Restore ${title} to case`}
        disabled={busy}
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
      shortcuts
      onChange={(next) => {
        if (!next) onRestore();
        else if (next.disposition === 'dismissed' && next.reason === 'other') onAskNote();
        else onDecide(next);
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
            disabled={busy}
          >
            {busy ? <Loader size={13} /> : <IconGavel size={16} />}
          </Button>
        </Tooltip>
      )}
    </CaseVerdictMenu>
  );
}

// The note an analyst can give when dismissing items as Other.
function OtherReasonDialog({
  opened,
  itemCount,
  busy,
  onCancel,
  onDismiss,
}: {
  opened: boolean;
  itemCount: number;
  // The dismissal is being saved.
  busy: boolean;
  onCancel: () => void;
  // Resolves to whether the dismissal was saved.
  onDismiss: (note: string) => Promise<boolean>;
}) {
  const [note, setNote] = useState('');
  const close = () => {
    setNote('');
    onCancel();
  };
  return (
    <Modal
      opened={opened}
      onClose={() => {
        if (!busy) close();
      }}
      closeOnClickOutside={!busy}
      closeOnEscape={!busy}
      title="Dismiss as Other"
      centered
      size="sm"
    >
      <Stack gap="sm">
        <Text size="sm" c="dimmed">
          {itemCount === 1
            ? 'Add an optional note explaining why this event is not part of the case.'
            : `Add an optional note explaining why these ${itemCount} items are not part of the case.`}
        </Text>
        <Textarea
          label="Analyst note"
          placeholder="Reason for dismissing this event…"
          description={`${note.length.toLocaleString()} / 2,000 characters`}
          minRows={3}
          maxRows={7}
          maxLength={2000}
          autosize
          value={note}
          onChange={(changeEvent) => setNote(changeEvent.currentTarget.value)}
          autoFocus
        />
        <Group justify="flex-end">
          <Button variant="subtle" color="gray" disabled={busy} onClick={close}>
            Cancel
          </Button>
          <Button
            color="forensicBlue"
            leftSection={<IconEyeOff size={14} />}
            loading={busy}
            disabled={busy}
            onClick={() => {
              void onDismiss(note).then((saved) => {
                if (saved) setNote('');
              });
            }}
          >
            Dismiss
          </Button>
        </Group>
      </Stack>
    </Modal>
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

// What a row and a card share: the item, the analyst's selection of it and
// the controls that act on it.
interface CaseItemProps {
  item: CaseItem;
  selectedEventId: string | null;
  // The item is in the analyst's selection of items to decide together.
  checked: boolean;
  // A decision on this item is being saved.
  busy: boolean;
  typeFilter: CaseTypeFilter;
  categories: AnnotationCategory[];
  onSelect: (point: CaseEvent) => void;
  // range: Shift was held, which selects the items from the last one chosen.
  onToggleChecked: (range: boolean) => void;
  onDecide: (decision: CaseDecision) => void;
  onRestore: () => void;
  onAskNote: () => void;
  onOpenContextMenu?: (position: { x: number; y: number }) => void;
  // The button that opens the item, which the keyboard focuses.
  openRef: (element: HTMLButtonElement | null) => void;
}

function CaseItemCheckbox({ title, checked, onToggle }: {
  title: string;
  checked: boolean;
  onToggle: (range: boolean) => void;
}) {
  return (
    <Checkbox
      size="xs"
      aria-label={`Select ${title}`}
      checked={checked}
      // The click carries Shift; the change event does not.
      onChange={() => {}}
      onClick={(clickEvent) => onToggle(clickEvent.shiftKey)}
      styles={{ input: { cursor: 'pointer' } }}
    />
  );
}

// One dense row per case item: time, score, object type, title, verdicts
// and the decisions.
function CaseEventRow({
  item,
  selectedEventId,
  checked,
  busy,
  typeFilter,
  categories,
  onSelect,
  onToggleChecked,
  onDecide,
  onRestore,
  onAskNote,
  onOpenContextMenu,
  openRef,
}: CaseItemProps) {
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
      className={`case-item case-event-row${selected ? ' case-event-row--selected' : ''}${checked ? ' case-event-row--checked' : ''}${isDismissed ? ' case-event-row--dismissed' : ''}`}
      style={{ '--case-type-color': objectTypeColor } as React.CSSProperties}
      onContextMenu={(contextMenuEvent) => {
        if (!onOpenContextMenu) return;
        contextMenuEvent.preventDefault();
        onOpenContextMenu({ x: contextMenuEvent.clientX, y: contextMenuEvent.clientY });
      }}
    >
      <Box className="case-event-row-check">
        <CaseItemCheckbox title={eventTitle} checked={checked} onToggle={onToggleChecked} />
      </Box>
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
        ref={openRef}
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
          busy={busy}
          onDecide={onDecide}
          onRestore={onRestore}
          onAskNote={onAskNote}
        />
      </Box>
    </Box>
  );
}

function CaseEventCard({
  item,
  selectedEventId,
  checked,
  busy,
  typeFilter,
  categories,
  onSelect,
  onToggleChecked,
  onSelectRelatedEvent,
  onDecide,
  onRestore,
  onAskNote,
  onOpenContextMenu,
  openRef,
}: CaseItemProps & { onSelectRelatedEvent: (event: EventDetail) => void }) {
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
        background: selected || checked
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
        <Box style={{ flexShrink: 0 }}>
          <CaseItemCheckbox title={eventTitle} checked={checked} onToggle={onToggleChecked} />
        </Box>
        <UnstyledButton
          ref={openRef}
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
            busy={busy}
            onDecide={onDecide}
            onRestore={onRestore}
            onAskNote={onAskNote}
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

// The last decision, which Undo returns to the decisions its points had.
interface UndoState {
  // Locks the Undo while it is being saved.
  key: string;
  points: DecidedPoint[];
  // The first item's title and how many items the decision covered.
  title: string;
  itemCount: number;
  label: string;
}

// One request of POST /api/case-dispositions that returns each point to the
// decision it had before: one decision per earlier decision.
function undoDecisions(points: DecidedPoint[]): CaseDispositionDecision[] {
  const decisions = new Map<string, CaseDispositionDecision>();
  for (const { eventId, previous } of points) {
    const key = previous ? `${previous.disposition}\u0000${previous.reason}\u0000${previous.note ?? ''}` : 'active';
    const decision = decisions.get(key)
      ?? (previous ? { ...previous, event_ids: [] } : { disposition: 'active' as const, event_ids: [] });
    decision.event_ids.push(eventId);
    decisions.set(key, decision);
  }
  return [...decisions.values()];
}

// The day of an item's first point, or its score band when the lane is
// ordered by score: the items' headings.
function groupKeyOf(item: CaseItem, sortBy: CaseSortBy): string {
  return sortBy === 'score' ? `score:${getThorScoreBand(item.points[0].score)}` : formatDayKey(item.points[0]);
}

function groupLabel(groupKey: string): string {
  if (!groupKey.startsWith('score:')) return formatDayLabel(groupKey);
  const band = groupKey.slice('score:'.length);
  const legend = THOR_SCORE_LEGEND.find((entry) => entry.band === band);
  return `${THOR_SCORE_BAND_LABELS[band as keyof typeof THOR_SCORE_BAND_LABELS].toUpperCase()} · ${legend?.label ?? ''}`;
}

export function CaseView({
  selectedEventId,
  lane: controlledLane,
  onLaneChange,
  refreshVersion,
  onSelectEvent,
  onMoveToEvent,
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
  const [sortBy, setSortBy] = useState<CaseSortBy>('time');
  const [categories, setCategories] = useState<AnnotationCategory[]>(ALL_CATEGORIES);
  // The search box, and the search the lane shows once typing pauses.
  const [searchText, setSearchText] = useState('');
  const [search, setSearch] = useState('');
  const [minScore, setMinScore] = useState(0);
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
  // The items whose decision is being saved: only their controls wait.
  const [pendingKeys, setPendingKeys] = useState<ReadonlySet<string>>(() => new Set());
  const pendingKeysRef = useRef(new Set<string>());
  // The items the analyst selected to decide together, and the item a
  // Shift-click selects from.
  const [checkedKeys, setCheckedKeys] = useState<ReadonlySet<string>>(() => new Set());
  const checkAnchorRef = useRef<string | null>(null);
  const [selectingAll, setSelectingAll] = useState(false);
  // The items Dismiss as Other asks a note for.
  const [noteItems, setNoteItems] = useState<CaseItem[] | null>(null);
  const [undoDecision, setUndoDecision] = useState<UndoState | null>(null);
  const undoCountRef = useRef(0);
  const [retryVersion, setRetryVersion] = useState(0);

  const viewportRef = useRef<HTMLDivElement>(null);
  const rootRef = useRef<HTMLDivElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const openButtonsRef = useRef(new Map<string, HTMLButtonElement>());
  const displayedDatasetKeyRef = useRef<string | null>(null);

  const queryTypes = useMemo(
    () => typeFilter === 'all' ? ALL_ANNOTATION_TYPES : [typeFilter],
    [typeFilter],
  );
  const runId = runFilter?.runId;
  const datasetKey = JSON.stringify([queryTypes, categories, lane, sortBy, sortDirection, runId ?? '', search, minScore]);
  const datasetKeyRef = useRef(datasetKey);
  datasetKeyRef.current = datasetKey;
  const filterKey = `${datasetKey}|${refreshVersion}|${retryVersion}`;
  const caseQuery = useMemo<CaseEventsQuery>(
    () => ({ types: queryTypes, categories, lane, runId, search, minScore, sortBy, sortDirection }),
    [categories, lane, minScore, queryTypes, runId, search, sortBy, sortDirection],
  );
  const laneFiltered = search !== '' || minScore > 0;

  const exportCurrentView = async (format: 'csv' | 'html') => {
    if (exportingFormat) return;
    setExportingFormat(format);
    setExportError(null);
    try {
      await api.downloadCaseExport(format, caseQuery);
    } catch (exportFailure: unknown) {
      setExportError(exportFailure instanceof Error
        ? exportFailure.message
        : 'The case export could not be downloaded.');
    } finally {
      setExportingFormat(null);
    }
  };

  // The lane shows a search once typing pauses; an emptied box at once.
  useEffect(() => {
    const text = searchText.trim();
    if (!text) {
      setSearch('');
      return;
    }
    const timeout = window.setTimeout(() => setSearch(text), SEARCH_DEBOUNCE_MS);
    return () => window.clearTimeout(timeout);
  }, [searchText]);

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
      setCheckedKeys(new Set());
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

  // Marks the items as being decided; false when one of them already is.
  const lockItems = useCallback((keys: string[]) => {
    if (keys.some((key) => pendingKeysRef.current.has(key))) return false;
    for (const key of keys) pendingKeysRef.current.add(key);
    setPendingKeys(new Set(pendingKeysRef.current));
    return true;
  }, []);

  const unlockItems = useCallback((keys: string[]) => {
    for (const key of keys) pendingKeysRef.current.delete(key);
    setPendingKeys(new Set(pendingKeysRef.current));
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

  // Takes the points that left the lane out of the shown items; the reload
  // after the decision corrects the totals.
  const removeShownPoints = useCallback((eventIds: Set<string>) => {
    let removed = 0;
    updateCards((current) => {
      const left = current.filter((event) => !eventIds.has(event.event_id));
      removed = current.length - left.length;
      return left;
    });
    setTotal((current) => Math.max(0, current - removed));
  }, [updateCards]);

  // Confirms or dismisses items (decision), or restores them (null), in one
  // request. The server decides every point of each item's source record,
  // loaded or not, and all of them or none; Undo returns the points of a
  // verdict to the decisions they had before.
  const decideItems = useCallback(async (items: CaseItem[], decision: CaseDecision | null) => {
    const keys = items.map((item) => item.key);
    if (items.length === 0 || !lockItems(keys)) return false;
    setActionError(null);
    const actionDatasetKey = datasetKeyRef.current;
    const eventIds = items.flatMap((item) => item.points.map((point) => point.event_id));
    try {
      const answer = await api.setCaseDispositions([decision
        ? { ...decision, event_ids: eventIds }
        : { disposition: 'active', event_ids: eventIds }]);
      const points = uniqueBy(answer.results.flatMap((result) => result.points), (point) => point.event_id);
      const decided = new Set(points.map((point) => point.event_id));
      const leavesLane = decision ? decidedLane(decision) !== lane : lane === 'dismissed';
      if (datasetKeyRef.current === actionDatasetKey && leavesLane) removeShownPoints(decided);
      setCheckedKeys((current) => {
        if (!keys.some((key) => current.has(key))) return current;
        const next = new Set(current);
        for (const key of keys) next.delete(key);
        return next;
      });
      if (decision) {
        undoCountRef.current += 1;
        setUndoDecision({
          key: `undo:${undoCountRef.current}`,
          points: points.map((point) => ({
            eventId: point.event_id,
            previous: currentCaseDecision(point.previous ?? undefined),
          })),
          title: eventTitleOf(items[0].points[0]),
          itemCount: items.length,
          label: decision.disposition === 'dismissed' ? 'Dismissed' : caseDecisionLabel(decision),
        });
      } else {
        // A restored point has nothing left to undo.
        setUndoDecision((current) => {
          const left = current?.points.filter((point) => !decided.has(point.eventId));
          if (!current || !left || left.length === current.points.length) return current;
          return left.length > 0 ? { ...current, points: left } : null;
        });
      }
      notifyAnnotationsChanged();
      refreshAfterAction();
      return true;
    } catch (failure) {
      setActionError(failure instanceof Error ? failure.message : 'Failed to save the case decision');
      return false;
    } finally {
      unlockItems(keys);
    }
  }, [lane, lockItems, notifyAnnotationsChanged, refreshAfterAction, removeShownPoints, unlockItems]);

  // Returns the points of the last verdict to the decisions they had.
  const undo = useCallback(async (state: UndoState) => {
    if (!lockItems([state.key])) return;
    setActionError(null);
    const actionDatasetKey = datasetKeyRef.current;
    try {
      await api.setCaseDispositions(undoDecisions(state.points), 'event');
      setUndoDecision((current) => current?.key === state.key ? null : current);
      if (datasetKeyRef.current === actionDatasetKey && lane === 'dismissed') {
        removeShownPoints(new Set(state.points.map((point) => point.eventId)));
      }
      notifyAnnotationsChanged();
      refreshAfterAction();
    } catch (failure) {
      setActionError(failure instanceof Error ? failure.message : 'Failed to undo the case decision');
    } finally {
      unlockItems([state.key]);
    }
  }, [lane, lockItems, notifyAnnotationsChanged, refreshAfterAction, removeShownPoints, unlockItems]);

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

  // The items under their headings: the day of their first point, or their
  // score band when the lane is ordered by score.
  const groupedItems = useMemo(() => {
    const groups: Array<{ groupKey: string; items: CaseItem[] }> = [];
    for (const item of groupSourceRecords(events)) {
      const groupKey = groupKeyOf(item, sortBy);
      const lastGroup = groups[groups.length - 1];
      if (!lastGroup || lastGroup.groupKey !== groupKey) {
        groups.push({ groupKey, items: [item] });
      } else {
        lastGroup.items.push(item);
      }
    }
    return groups;
  }, [events, sortBy]);
  // The items in the order the view shows them.
  const shownItems = useMemo(() => groupedItems.flatMap((group) => group.items), [groupedItems]);
  const checkedItems = useMemo(
    () => shownItems.filter((item) => checkedKeys.has(item.key)),
    [checkedKeys, shownItems],
  );
  const currentItem = shownItems.find((item) => item.points.some((point) => point.event_id === selectedEventId));

  // Adds the item to the selection or takes it out; with Shift, every item
  // from the one chosen last up to it.
  const toggleChecked = (item: CaseItem, range: boolean) => {
    const order = shownItems.map((shown) => shown.key);
    const anchor = checkAnchorRef.current;
    setCheckedKeys((current) => {
      const next = new Set(current);
      const check = !current.has(item.key);
      const to = order.indexOf(item.key);
      const from = range && anchor !== null ? order.indexOf(anchor) : -1;
      const keys = from < 0 ? [item.key] : order.slice(Math.min(from, to), Math.max(from, to) + 1);
      for (const key of keys) {
        if (!check) next.delete(key);
        else if (next.size < MAX_DECISION_ITEMS) next.add(key);
      }
      return next;
    });
    checkAnchorRef.current = item.key;
  };

  // Selects every item of the lane: the loaded ones, then those of the pages
  // still to load, up to the most one decision covers.
  const checkAll = async () => {
    const datasetAtStart = datasetKeyRef.current;
    let rows = events;
    let more = hasMore;
    setCheckedKeys(new Set(groupSourceRecords(rows).slice(0, MAX_DECISION_ITEMS).map((item) => item.key)));
    if (!more) return;
    setSelectingAll(true);
    try {
      while (more && groupSourceRecords(rows).length < MAX_DECISION_ITEMS && datasetKeyRef.current === datasetAtStart) {
        let answered = false;
        await loadMoreCards(caseQuery, {
          fallbackError: 'Failed to load more case events',
          onAnswer: (data, shown) => {
            showTotals(data);
            answered = true;
            more = data.has_more;
            rows = shown;
          },
        });
        if (!answered) break;
      }
      if (datasetKeyRef.current === datasetAtStart) {
        setCheckedKeys(new Set(groupSourceRecords(rows).slice(0, MAX_DECISION_ITEMS).map((item) => item.key)));
      }
    } finally {
      setSelectingAll(false);
    }
  };

  // The items a key or the selection's controls act on: the selection, or
  // else the current item.
  const keyTargets = () => (checkedItems.length > 0 ? checkedItems : currentItem ? [currentItem] : []);

  const askNote = (items: CaseItem[]) => {
    if (items.length > 0 && !items.some((item) => pendingKeys.has(item.key))) setNoteItems(items);
  };

  const chooseVerdict = (items: CaseItem[], decision: CaseDecision | null) => {
    if (decision?.disposition === 'dismissed' && decision.reason === 'other') askNote(items);
    else void decideItems(items, decision);
  };

  const focusItem = (item: CaseItem) => {
    openButtonsRef.current.get(item.key)?.focus();
  };

  useCaseKeyboard(rootRef, {
    onMove: (step) => {
      if (shownItems.length === 0) return;
      let index = currentItem ? shownItems.indexOf(currentItem) : -1;
      if (index < 0) {
        index = shownItems.findIndex((item) => openButtonsRef.current.get(item.key)
          ?.closest('.case-item')?.contains(document.activeElement));
      }
      const next = index < 0
        ? shownItems[step > 0 ? 0 : shownItems.length - 1]
        : shownItems[Math.min(shownItems.length - 1, Math.max(0, index + step))];
      (onMoveToEvent ?? onSelectEvent)(next.points[0]);
      focusItem(next);
      if (next === shownItems[shownItems.length - 1] && hasMore) void loadMore();
    },
    onToggleChecked: () => {
      if (currentItem) toggleChecked(currentItem, false);
    },
    onVerdict: (index) => {
      // A dismissed item offers Restore only, as its row does.
      if (lane === 'dismissed') return;
      chooseVerdict(keyTargets(), CASE_VERDICTS[index]);
    },
    onRestore: () => {
      const items = keyTargets().filter((item) => lane === 'dismissed' || itemDecision(item.points[0]).decision);
      void decideItems(items, null);
    },
    onOpenMenu: () => {
      if (!currentItem || !onOpenContextMenu) return;
      const button = openButtonsRef.current.get(currentItem.key);
      // The menu gives the focus back to the item when it closes.
      button?.focus();
      const rect = button?.getBoundingClientRect();
      onOpenContextMenu(currentItem.points[0], { x: (rect?.left ?? 0) + 16, y: rect?.bottom ?? 0 });
    },
    onFocusSearch: () => searchRef.current?.focus(),
    onClearChecked: () => {
      if (checkedKeys.size === 0) return false;
      setCheckedKeys(new Set());
      return true;
    },
  });

  const toggleCategory = (category: AnnotationCategory) => {
    setCategories((current) => current.includes(category)
      ? current.filter((value) => value !== category)
      : ALL_CATEGORIES.filter((value) => value === category || current.includes(value)));
  };

  // A new order starts the lane at its first page and at the top.
  const restartLane = () => {
    clearCards(true);
    viewportRef.current?.scrollTo({ top: 0 });
    setTotal(0);
  };

  const toggleSortDirection = () => {
    restartLane();
    setSortDirection((current) => current === 'desc' ? 'asc' : 'desc');
  };

  const changeSortBy = (value: CaseSortBy) => {
    if (value === sortBy) return;
    restartLane();
    setSortBy(value);
    // Highest scores and newest times first.
    setSortDirection('desc');
  };

  const allChecked = shownItems.length > 0 && checkedItems.length === shownItems.length && !hasMore;
  // The decision every selected item has, which the selection's menu marks
  // and can withdraw.
  const checkedDecisions = checkedItems.map((item) => itemDecision(item.points[0]).decision);
  const sharedDecision = checkedDecisions.every((decision) => sameCaseDecision(decision, checkedDecisions[0]))
    ? checkedDecisions[0]
    : undefined;
  const noteBusy = noteItems?.some((item) => pendingKeys.has(item.key)) ?? false;
  const sortLabels = sortBy === 'score'
    ? { desc: 'Highest first', asc: 'Lowest first', show: { desc: 'Show lowest scores first', asc: 'Show highest scores first' }, aria: 'Sort case events lowest score first' }
    : { desc: 'Newest first', asc: 'Oldest first', show: { desc: 'Show oldest first', asc: 'Show newest first' }, aria: 'Sort case events oldest first' };
  const itemProps = (item: CaseItem) => ({
    item,
    selectedEventId,
    checked: checkedKeys.has(item.key),
    busy: pendingKeys.has(item.key),
    typeFilter,
    categories,
    onSelect: onSelectEvent,
    onToggleChecked: (range: boolean) => toggleChecked(item, range),
    onDecide: (decision: CaseDecision) => void decideItems([item], decision),
    onRestore: () => void decideItems([item], null),
    onAskNote: () => askNote([item]),
    onOpenContextMenu: onOpenContextMenu
      ? (position: { x: number; y: number }) => onOpenContextMenu(item.points[0], position)
      : undefined,
    openRef: (element: HTMLButtonElement | null) => {
      if (element) openButtonsRef.current.set(item.key, element);
      else openButtonsRef.current.delete(item.key);
    },
  });

  return (
    <Box
      ref={rootRef}
      className="case-view"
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
      <Box className="case-view-toolbar">
        <Group className="case-view-toolbar-row" justify="space-between" gap="sm">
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
          <Group className="case-view-toolbar-actions" gap="sm">
            {/* A phone reads the lane's count on its control, unless a search narrows it. */}
            <Text
              size="xs"
              c="dimmed"
              ff="monospace"
              visibleFrom={laneFiltered ? undefined : 'sm'}
              style={{ whiteSpace: 'nowrap' }}
            >
              {loading && events.length === 0
                ? 'Loading…'
                : laneFiltered
                  ? `${total.toLocaleString()} of ${laneTotals[lane].toLocaleString()} timeline point${laneTotals[lane] === 1 ? '' : 's'}`
                  : `${total.toLocaleString()} timeline point${total === 1 ? '' : 's'}`}
            </Text>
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

        <Group className="case-view-toolbar-row" gap="xs">
          <Group className="case-view-search-group" gap="xs" wrap="nowrap">
            <Tooltip label={allChecked ? 'Clear the selection' : 'Select every item in the lane'}>
              <Checkbox
                size="xs"
                aria-label="Select all items in the lane"
                checked={allChecked}
                indeterminate={!allChecked && checkedItems.length > 0}
                disabled={shownItems.length === 0 || selectingAll}
                onChange={() => {
                  if (checkedItems.length > 0) setCheckedKeys(new Set());
                  else void checkAll();
                }}
              />
            </Tooltip>
            <TextInput
              ref={searchRef}
              className="case-view-search"
              size="xs"
              value={searchText}
              onChange={(changeEvent) => setSearchText(changeEvent.currentTarget.value)}
              onKeyDown={(keyEvent) => {
                if (keyEvent.key === 'Escape' && searchText) {
                  keyEvent.stopPropagation();
                  setSearchText('');
                }
              }}
              placeholder="Search this lane"
              aria-label="Search the lane"
              leftSection={<IconSearch size={14} />}
              rightSection={searchText ? (
                <UnstyledButton aria-label="Clear the lane search" onClick={() => setSearchText('')}>
                  <IconX size={12} />
                </UnstyledButton>
              ) : null}
            />
            <NativeSelect
              size="xs"
              aria-label="Minimum score"
              value={String(minScore)}
              onChange={(changeEvent) => setMinScore(Number(changeEvent.currentTarget.value))}
              data={MIN_SCORE_OPTIONS}
            />
          </Group>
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
          <Group gap="xs" wrap="nowrap">
            <Group gap={6} wrap="nowrap">
              <Button
                size="xs"
                variant={categories.includes('human') ? 'light' : 'subtle'}
                color="forensicGreen"
                leftSection={<IconUser size={14} />}
                onClick={() => toggleCategory('human')}
                aria-pressed={categories.includes('human')}
              >
                Human
              </Button>
              <Button
                size="xs"
                variant={categories.includes('agent') ? 'light' : 'subtle'}
                color="forensicBlue"
                leftSection={<IconRobot size={14} />}
                onClick={() => toggleCategory('agent')}
                aria-pressed={categories.includes('agent')}
              >
                AI
              </Button>
            </Group>
            <SegmentedControl
              size="xs"
              value={sortBy}
              onChange={(value) => changeSortBy(value as CaseSortBy)}
              data={[
                { value: 'time', label: 'Time' },
                { value: 'score', label: 'Score' },
              ]}
              aria-label="Sort case items by"
            />
            <Tooltip label={sortLabels.show[sortDirection]}>
              <Button
                variant="subtle"
                color="gray"
                size="xs"
                px="xs"
                rightSection={sortDirection === 'desc'
                  ? <IconArrowDown size={14} />
                  : <IconArrowUp size={14} />}
                aria-label={sortLabels.aria}
                aria-pressed={sortDirection === 'asc'}
                onClick={toggleSortDirection}
              >
                {/* A phone shows the arrow only; the tooltip and the name say it. */}
                <Box component="span" visibleFrom="xs">{sortLabels[sortDirection]}</Box>
              </Button>
            </Tooltip>
          </Group>
        </Group>
      </Box>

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
            // A 24 px target (WCAG 2.5.8); compact-xs is 22.
            style={{ flexShrink: 0, '--button-height': '24px' }}
          >
            Show all items
          </Button>
        </Group>
      ) : null}

      {checkedItems.length > 0 ? (
        <Group
          role="toolbar"
          aria-label="Selected items"
          className="case-view-selection"
          gap="sm"
          px="md"
          py={6}
        >
          <Text size="xs" fw={700}>
            {`${checkedItems.length.toLocaleString()} selected`}
          </Text>
          {checkedItems.length >= MAX_DECISION_ITEMS ? (
            <Text size="xs" c="dimmed">
              {`(the most one decision covers)`}
            </Text>
          ) : null}
          {selectingAll ? <Loader size={12} /> : null}
          {lane === 'dismissed' ? (
            <Button
              size="compact-xs"
              variant="light"
              color="gray"
              leftSection={<IconRestore size={13} />}
              disabled={checkedItems.some((item) => pendingKeys.has(item.key))}
              onClick={() => void decideItems(checkedItems, null)}
            >
              {`Restore ${checkedItems.length.toLocaleString()} selected item${checkedItems.length === 1 ? '' : 's'}`}
            </Button>
          ) : (
            <CaseVerdictMenu
              decision={sharedDecision}
              position="bottom-start"
              withinPortal
              shortcuts
              onChange={(next) => chooseVerdict(checkedItems, next)}
            >
              {(buttonRef) => (
                <Button
                  ref={buttonRef}
                  size="compact-xs"
                  variant="light"
                  color="forensicBlue"
                  leftSection={checkedItems.some((item) => pendingKeys.has(item.key))
                    ? <Loader size={12} />
                    : <IconGavel size={14} />}
                  rightSection={<IconChevronDown size={12} />}
                  disabled={checkedItems.some((item) => pendingKeys.has(item.key))}
                  aria-label={`Verdict on ${checkedItems.length} selected item${checkedItems.length === 1 ? '' : 's'}`}
                >
                  Verdict
                </Button>
              )}
            </CaseVerdictMenu>
          )}
          <Button
            size="compact-xs"
            variant="subtle"
            color="gray"
            leftSection={<IconX size={12} />}
            onClick={() => setCheckedKeys(new Set())}
          >
            Clear selection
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
              {undoDecision.itemCount > 1
                ? `${undoDecision.itemCount.toLocaleString()} items`
                : undoDecision.points.length === 1
                  ? undoDecision.title
                  : `${undoDecision.title} · ${undoDecision.points.length} points`}
            </Text>
            <Button
              size="compact-xs"
              variant="light"
              color="forensicBlue"
              leftSection={pendingKeys.has(undoDecision.key)
                ? <Loader size={12} />
                : <IconRestore size={13} />}
              disabled={pendingKeys.has(undoDecision.key)}
              onClick={() => void undo(undoDecision)}
            >
              Undo
            </Button>
          </Group>
        </Alert>
      )}

      <OtherReasonDialog
        opened={noteItems !== null}
        itemCount={noteItems?.length ?? 1}
        busy={noteBusy}
        onCancel={() => setNoteItems(null)}
        onDismiss={async (note) => {
          if (!noteItems) return false;
          const saved = await decideItems(noteItems, { disposition: 'dismissed', reason: 'other', note });
          if (saved) setNoteItems(null);
          return saved;
        }}
      />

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
                  : laneFiltered
                    ? 'Nothing in this lane matches'
                    : CASE_LANE_DETAILS[lane].emptyTitle}
              </Text>
              <Text size="xs" c="dimmed" maw={420}>
                {categories.length === 0
                  ? 'Select Human, AI, or both to show their annotations.'
                  : laneFiltered
                    ? 'Clear the search or the score filter to see the whole lane.'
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
              <Box component="section" key={group.groupKey} mb="sm">
                <Text className="case-event-list-day" size="xs" fw={700} ff="monospace" c="gray.1">
                  {groupLabel(group.groupKey)}
                </Text>
                {group.items.map((item) => (
                  <CaseEventRow key={item.key} {...itemProps(item)} />
                ))}
              </Box>
            )) : groupedItems.map((group) => (
              <Box component="section" key={group.groupKey} mb="lg">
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
                      {groupLabel(group.groupKey)}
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
                      <CaseEventCard {...itemProps(item)} onSelectRelatedEvent={onSelectEvent} />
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
                  {sortBy === 'time' && sortDirection === 'desc'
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
