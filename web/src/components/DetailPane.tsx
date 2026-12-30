import { memo, useState, useCallback, useEffect, useRef } from 'react';
import {
  Box,
  Alert,
  Group,
  Text,
  Tabs,
  ActionIcon,
  TextInput,
  Textarea,
  Button,
  Badge,
  Popover,
  ScrollArea,
  Tooltip,
  Stack,
} from '@mantine/core';
import {
  IconX,
  IconCopy,
  IconCheck,
  IconStar,
  IconStarFilled,
  IconMessageCircle,
  IconRobot,
  IconUser,
  IconBinaryTree,
  IconClock,
  IconFolder,
  IconSearch,
  IconArrowLeft,
  IconExternalLink,
  IconTags,
  IconGavel,
  IconTrash,
} from '@tabler/icons-react';
import ReactMarkdown, { type Components } from 'react-markdown';
import type {
  AnnotationProvenance,
  CaseDecision,
  Comment,
  EventDetail,
  EventSummary,
  TagAnnotation,
} from '../api/types';
import { getCommentDisplayText, labelProvenanceRelationship } from '../utils/annotationPresentation';
import { caseDecisionLabel, currentCaseDecision } from '../utils/caseDecision';
import { assessmentConfidencePercent } from '../utils/assessmentConfidence';
import { verdictSummaryLines } from '../utils/assessmentConsensus';
import { formatEventTime, formatUtcDateTime, getEventTimeState } from '../utils/eventTime';
import { prettifyJSON } from '../utils/rawJson';
import { keySubjectFieldLines } from '../utils/structuredData';
import { getThorScoreColor } from '../utils/thorScore';
import { timeKindLabel } from '../utils/timeKind';
import {
  OverviewDetails,
  ReasonsDetails,
  ReferencesDetails,
  SubjectDetails,
} from './StructuredEventData';
import { CLOSE_DETAIL_KEYS } from '../hooks/shortcuts';
import {
  useAnnotationDraft,
  useDetailsMemory,
  type AnnotationDraft,
  type AnnotationDrafts,
} from '../hooks/useAnnotationDrafts';
import { extractParentPath } from '../hooks/useKeyboard';
import { AIAssessmentCards, AIVerdictSummary } from './AIAssessmentCards';
import { CaseVerdictMenu } from './CaseVerdictMenu';
import { EvidenceDisclosure } from './EvidenceDisclosure';
import { GuardedTabPanel } from './PanelBoundary';
import { systemTreeTabOf } from '../utils/systemTree';
import { ProcessFactsSection } from './ProcessFacts';
import { ProcessTreeSection } from './ProcessTree';
import { RawRecordView } from './RawRecordView';
import { RoleAlert } from './RoleAlert';
import { tourAnchor } from '../tour/tours';

interface DetailPaneProps {
  event: EventDetail | null;
  showScanStatus?: boolean;
  comparedHostnames: string[];
  tagInputRef: React.RefObject<HTMLInputElement>;
  // Focuses the tag field when the pane mounts (in a dialog, too).
  autoFocusTag?: boolean;
  onClose: () => void;
  onAddTag: (tag: string) => void | Promise<void>;
  onRemoveTag: (tag: string) => void | Promise<void>;
  onAddComment: (comment: string) => void | Promise<void>;
  // Deletes a comment (App offers Undo). Without it the comments have no
  // delete control.
  onDeleteComment?: (comment: Comment) => void | Promise<void>;
  onToggleBookmark: () => void;
  // Records the analyst's case verdict, or withdraws it (null). Without it the
  // pane offers no Verdict menu.
  onSetCaseDisposition?: (decision: CaseDecision | null) => void | Promise<void>;
  onShowRelatedLocation: (parentPath: string) => void;
  onShowRelatedTime: (timestamp: string) => void;
  onShowRelatedElement: (value: string) => void;
  parentEvent?: EventDetail;
  referenceTarget?: string;
  onBack?: () => void;
  onRevealInTimeline?: (event: EventDetail, referenceTarget?: string) => void;
  onSelectRelatedEvent: (
    event: EventSummary,
    referenceTarget?: string,
  ) => void | Promise<void>;
  // Shows the scan of a process event in the System view, at that process.
  onOpenProcesses?: (eventId: string) => void;
  // Shows the event's place in the process, file or registry tree of its
  // system.
  onShowInSystem?: () => void;
  // Shows the image of a process in the file tree of its system.
  onShowImageInFileTree?: () => void;
  // Opens the dialog that starts an AI investigation of the event.
  onInvestigate?: () => void;
  onOpenContextMenu?: (event: EventDetail, position: { x: number; y: number }) => void;
}

// Verdicts (suspicious, benign, false positive) are in the Verdict menu, as
// case dispositions.
const SUGGESTED_TAGS = [
  'IOC',
  'lateral-movement',
  'persistence',
  'exfiltration',
  'needs-review',
];

const VERDICT_COLORS: Record<string, string> = {
  'confirmed:malicious': 'red',
  'confirmed:suspicious': 'orange',
};

const AI_COMMENT_PREFIX = '[AI agent] ';

function isAIComment(comment: Comment): boolean {
  return comment.category === 'agent' || comment.comment.startsWith(AI_COMMENT_PREFIX);
}

// An AI run's comment is withdrawn by undoing the run; the analyst deletes
// every other comment, also an AI comment that no run wrote.
function canDeleteComment(comment: Comment): boolean {
  return !(comment.category === 'agent' && comment.provenance);
}

// The Markdown element map of each comment author. It is built once: a map
// created per render gives React new element types every time, so it would
// rebuild each comment's DOM instead of keeping it.
function markdownComponents(color: string, borderColor: string): Components {
  return {
    p: ({ children }) => <Text size="sm" mb="xs" style={{ marginTop: 0 }}>{children}</Text>,
    h1: ({ children }) => <Text size="lg" fw={700} mb="xs" mt="md">{children}</Text>,
    h2: ({ children }) => <Text size="md" fw={600} mb="xs" mt="md">{children}</Text>,
    h3: ({ children }) => <Text size="sm" fw={600} mb="xs" mt="md">{children}</Text>,
    ul: ({ children }) => <Box component="ul" style={{ marginLeft: 16, marginTop: 4, marginBottom: 8 }}>{children}</Box>,
    ol: ({ children }) => <Box component="ol" style={{ marginLeft: 16, marginTop: 4, marginBottom: 8 }}>{children}</Box>,
    li: ({ children }) => <Text component="li" size="sm" mb={2}>{children}</Text>,
    code: ({ children }) => (
      <Box
        component="code"
        p="2px 4px"
        style={{
          background: 'var(--mantine-color-dark-5)',
          borderRadius: 'var(--mantine-radius-xs)',
          fontSize: 12,
          fontFamily: 'monospace',
        }}
      >
        {children}
      </Box>
    ),
    pre: ({ children }) => (
      <Box
        component="pre"
        p="xs"
        mb="xs"
        style={{
          background: 'var(--mantine-color-dark-5)',
          borderRadius: 'var(--mantine-radius-xs)',
          overflow: 'auto',
          fontSize: 11,
          fontFamily: 'monospace',
        }}
      >
        {children}
      </Box>
    ),
    blockquote: ({ children }) => (
      <Box
        pl="sm"
        ml="sm"
        style={{
          borderLeft: `3px solid ${borderColor}`,
          fontStyle: 'italic',
        }}
      >
        {children}
      </Box>
    ),
    a: ({ children, href }) => (
      <Text
        component="a"
        href={href}
        target="_blank"
        rel="noopener noreferrer"
        c={color}
        style={{ textDecoration: 'underline' }}
      >
        {children}
      </Text>
    ),
    strong: ({ children }) => <Text component="strong" fw={600}>{children}</Text>,
    em: ({ children }) => <Text component="em" fs="italic">{children}</Text>,
    // An image element would request its address as soon as the comment is
    // shown, so an agent's comment could call out with no click. It shows as
    // its alt text; the address is on hover.
    img: ({ alt, src }) => (
      <Text component="span" c="dimmed" title={src}>
        {alt ? `[image: ${alt}]` : '[image]'}
      </Text>
    ),
  };
}

const AI_COMMENT_MARKDOWN = markdownComponents('forensicBlue', 'var(--mantine-color-forensicBlue-6)');
const ANALYST_COMMENT_MARKDOWN = markdownComponents('forensicGreen', 'var(--mantine-color-forensicGreen-6)');

function getCommentPresentation(comment: Comment) {
  const isAI = isAIComment(comment);
  return {
    isAI,
    label: isAI ? 'AI agent' : 'Analyst',
    icon: isAI ? <IconRobot size={14} /> : <IconUser size={14} />,
    color: isAI ? 'forensicBlue' : 'forensicGreen',
    borderColor: isAI
      ? 'var(--mantine-color-forensicBlue-6)'
      : 'var(--mantine-color-forensicGreen-6)',
    background: isAI
      ? 'color-mix(in srgb, var(--mantine-color-forensicBlue-9) 30%, var(--mantine-color-dark-6))'
      : 'color-mix(in srgb, var(--mantine-color-forensicGreen-9) 28%, var(--mantine-color-dark-6))',
    markdown: isAI ? AI_COMMENT_MARKDOWN : ANALYST_COMMENT_MARKDOWN,
    text: getCommentDisplayText(comment),
  };
}

interface CommentCardProps {
  comment: Comment;
  currentEventId: string;
  onSelectRelatedEvent: DetailPaneProps['onSelectRelatedEvent'];
  // Absent for a comment the analyst cannot delete.
  onDelete?: (comment: Comment) => void;
}

// Memoized: the pane renders again for a Copy click or a save, and parsing
// every comment's Markdown again is the Comments tab's main cost.
const CommentCard = memo(function CommentCard({
  comment,
  currentEventId,
  onSelectRelatedEvent,
  onDelete,
}: CommentCardProps) {
  const presentation = getCommentPresentation(comment);
  return (
    <Box
      p="sm"
      style={{
        background: presentation.background,
        borderRadius: 'var(--mantine-radius-sm)',
        borderLeft: `3px solid ${presentation.borderColor}`,
        boxShadow: 'inset 0 0 0 1px rgba(255, 255, 255, 0.03)',
      }}
    >
      <Group justify="space-between" mb="xs" align="center">
        <Group gap="xs">
          <Badge
            size="sm"
            variant="light"
            color={presentation.color}
            leftSection={presentation.icon}
            styles={{ section: { display: 'flex', alignItems: 'center' } }}
          >
            {presentation.label}
          </Badge>
          <Text size="xs" c="dimmed" ff="monospace">
            #{comment.id}
          </Text>
        </Group>
        <Group gap={4} wrap="nowrap">
          <Text size="xs" c="dimmed">
            {formatUtcDateTime(comment.created_at)}
          </Text>
          {onDelete ? (
            <ActionIcon
              size="sm"
              variant="subtle"
              color="gray"
              onClick={() => onDelete(comment)}
              aria-label={`Delete comment #${comment.id}`}
              title="Delete comment"
            >
              <IconTrash size={14} />
            </ActionIcon>
          ) : null}
        </Group>
      </Group>
      <Box
        style={{
          fontSize: 13,
          lineHeight: 1.6,
          color: 'var(--mantine-color-gray-0)',
        }}
      >
        <ReactMarkdown components={presentation.markdown}>
          {presentation.text}
        </ReactMarkdown>
      </Box>
      {presentation.isAI ? (
        <EvidenceDisclosure
          provenance={comment.provenance}
          currentEventId={currentEventId}
          onSelectEvent={(relatedEvent) => onSelectRelatedEvent(relatedEvent)}
        />
      ) : null}
    </Box>
  );
});

// The inspector's tooltips that say more than their target shows open on
// keyboard focus and on a tap too; their targets take the focus.
const FOCUS_TOOLTIP_EVENTS = { hover: true, focus: true, touch: true };

function annotationProvenanceLabel(kind: string, provenance?: AnnotationProvenance) {
  if (!provenance) {
    return (
      <Text size="xs">
        {kind} created by an AI agent. Run attribution is unavailable for this legacy annotation.
      </Text>
    );
  }

  const relationship = provenance.relationship
    ? labelProvenanceRelationship(provenance, provenance.relationship)
    : null;

  return (
    <Stack gap={2}>
      <Text size="xs" fw={600}>{kind}</Text>
      <Text size="xs">Scenario: {provenance.scenario_id}</Text>
      <Text size="xs" ff="monospace">Run: {provenance.run_id}</Text>
      {provenance.seed_event_id && (
        <Text size="xs" ff="monospace">Seed: {provenance.seed_event_id}</Text>
      )}
      {relationship && (
        <Text size="xs">{relationship.label}: {relationship.text}</Text>
      )}
      {provenance.reason && (
        <Text size="xs">Reason: {provenance.reason}</Text>
      )}
    </Stack>
  );
}

function hasReferences(rawReferences: string | undefined): boolean {
  const value = rawReferences?.trim();
  if (!value) return false;

  try {
    const parsed: unknown = JSON.parse(value);
    if (parsed == null) return false;
    if (Array.isArray(parsed)) return parsed.length > 0;
    if (typeof parsed === 'object') {
      return Object.keys(parsed as Record<string, unknown>).length > 0;
    }
    if (typeof parsed === 'string') return parsed.trim().length > 0;
    return true;
  } catch {
    return true;
  }
}

function SourceScanStatus({ event }: { event: EventDetail }) {
  if (!event.scan_state || event.scan_state === 'complete') return null;
  const presentation = {
    receiving: {
      color: 'cyan',
      label: 'Receiving',
      description: 'This is valid evidence; additional findings may appear.',
    },
    partial: {
      color: 'orange',
      label: 'Partial',
      description: 'Completion is not confirmed; missing findings are not negative evidence.',
    },
    unknown: {
      color: 'gray',
      label: 'Unknown',
      description: 'Scan completion could not be determined; missing findings are not negative evidence.',
    },
  }[event.scan_state];

  return (
    <Box
      px="xs"
      py={6}
      mb="xs"
      style={{
        borderLeft: `2px solid var(--mantine-color-${presentation.color}-6)`,
        background: `color-mix(in srgb, var(--mantine-color-${presentation.color}-9) 14%, var(--mantine-color-dark-7))`,
      }}
    >
      <Group align="center" gap="xs" wrap="nowrap">
        <Badge size="xs" variant="light" color={presentation.color} style={{ flexShrink: 0 }}>
          {presentation.label}
        </Badge>
        <Text size="xs" c="gray.2" lh={1.35}>
          <Text component="span" inherit fw={600}>Source scan:</Text>{' '}
          {presentation.description}
        </Text>
      </Group>
    </Box>
  );
}

function eventTags(event: EventDetail): TagAnnotation[] {
  return event.tag_details?.length
    ? event.tag_details
    : (event.tags || []).map((name) => ({ name, category: 'human' }));
}

function getDetailContent(event: EventDetail, tab: string): string {
  switch (tab) {
    case 'overview': {
      const tags = eventTags(event).map((tag) => tag.name);
      return [
        ...verdictSummaryLines(event.ai_assessments || []),
        ...keySubjectFieldLines(event.raw_object),
        tags.length > 0 ? `Tags: ${tags.join(', ')}` : '',
        `Type: ${event.object_type}`,
        `Timeline time: ${formatEventTime(event)}`,
        `Time kind: ${timeKindLabel(event.time_kind)} (${event.time_kind})`,
        event.time_basis ? `Time basis: ${event.time_basis}` : '',
        event.observed_at ? `Observed at: ${formatUtcDateTime(event.observed_at)}` : '',
        event.record_kind ? `Record role: ${event.record_kind}` : '',
        event.hostname ? `Hostname: ${event.hostname}` : '',
        event.module ? `Module: ${event.module}` : '',
        event.scan_id ? `Scan ID: ${event.scan_id}` : '',
        event.scan_state ? `Source scan status: ${event.scan_state}` : '',
        event.scan_first_received_at
          ? `First record received: ${formatUtcDateTime(event.scan_first_received_at)}`
          : '',
        event.scan_last_received_at
          ? `Last record received: ${formatUtcDateTime(event.scan_last_received_at)}`
          : '',
        event.source_file
          ? `Source: ${event.source_file}${event.source_line ? `:${event.source_line}` : ''}`
          : '',
        `Entity: ${event.entity}`,
        `Object ID: ${event.object_id}`,
      ].filter(Boolean).join('\n');
    }
    case 'subject':
      return prettifyJSON(event.raw_object);
    case 'raw':
      return prettifyJSON(event.raw_record);
    case 'reasons':
      return prettifyJSON(event.raw_reasons);
    case 'refs':
      return prettifyJSON(event.raw_references);
    case 'assessments':
      return (event.ai_assessments || []).map((assessment) => {
        const assessedAt = assessment.assessed_at
          || assessment.created_at;
        return [
          `Verdict: ${assessment.verdict}`,
          `Confidence: ${assessmentConfidencePercent(assessment.confidence)}%`,
          `Summary: ${assessment.summary}`,
          assessment.scenario_id ? `Scenario: ${assessment.scenario_id}` : '',
          assessment.scenario_version ? `Scenario version: ${assessment.scenario_version}` : '',
          assessment.run_id ? `Run: ${assessment.run_id}` : '',
          assessment.provider ? `Provider: ${assessment.provider}` : '',
          assessment.model ? `Model: ${assessment.model}` : '',
          assessment.worker_version ? `Worker version: ${assessment.worker_version}` : '',
          assessment.schema_version ? `Schema version: ${assessment.schema_version}` : '',
          assessedAt ? `Assessed at: ${formatUtcDateTime(assessedAt)}` : '',
          assessment.evidence_event_ids?.length
            ? `Evidence event IDs: ${assessment.evidence_event_ids.join(', ')}`
            : '',
        ].filter(Boolean).join('\n');
      }).join('\n\n');
    case 'comments':
      return (event.comments || []).map((comment) => [
        `${isAIComment(comment) ? 'AI agent' : 'Analyst'}, ${formatUtcDateTime(comment.created_at)} (comment #${comment.id})`,
        getCommentDisplayText(comment),
      ].join('\n')).join('\n\n');
    default:
      return '';
  }
}

// Whether getDetailContent(event, tab) has anything to copy, without building
// the text: a raw record can be megabytes, so the text is built on a Copy click.
function hasDetailContent(event: EventDetail, tab: string): boolean {
  switch (tab) {
    case 'overview':
      return true;
    case 'subject':
      return Boolean(event.raw_object?.trim());
    case 'raw':
      return Boolean(event.raw_record?.trim());
    case 'reasons':
      return Boolean(event.raw_reasons?.trim());
    case 'refs':
      return Boolean(event.raw_references?.trim());
    case 'assessments':
      return Boolean(event.ai_assessments?.length);
    case 'comments':
      return Boolean(event.comments?.length);
    default:
      return false;
  }
}

interface SaveState {
  saving: boolean;
  error: string | null;
}

const IDLE_SAVE: SaveState = { saving: false, error: null };

// A save belongs to the event it was started for, like its draft: another
// event shows its own Add buttons and errors, and a save that finishes after
// the pane moved on reports to the event it was made for. Only events with a
// save running or failed keep an entry.
type SavesByEvent = Record<string, Partial<Record<keyof AnnotationDraft, SaveState>>>;

function getSave(saves: SavesByEvent, eventId: string, field: keyof AnnotationDraft): SaveState {
  return saves[eventId]?.[field] ?? IDLE_SAVE;
}

function updateSave(
  saves: SavesByEvent,
  eventId: string,
  field: keyof AnnotationDraft,
  update: Partial<SaveState>,
): SavesByEvent {
  if (!eventId) return saves;
  const previous = getSave(saves, eventId, field);
  const next = { ...previous, ...update };
  if (next.saving === previous.saving && next.error === previous.error) return saves;
  const fields = { ...saves[eventId], [field]: next };
  if (!next.saving && !next.error) delete fields[field];
  const updated = { ...saves, [eventId]: fields };
  if (Object.keys(fields).length === 0) delete updated[eventId];
  return updated;
}

interface TagComposerProps {
  drafts: AnnotationDrafts;
  eventId: string;
  inputRef: React.RefObject<HTMLInputElement>;
  autoFocus: boolean;
  error: string | null;
  onClearError: () => void;
  onAdd: () => void;
}

function TagComposer({ drafts, eventId, inputRef, autoFocus, error, onClearError, onAdd }: TagComposerProps) {
  const tag = useAnnotationDraft(drafts, eventId, 'tag');
  return (
    <TextInput
      ref={inputRef}
      // data-autofocus is where a dialog's focus trap puts the focus.
      autoFocus={autoFocus}
      data-autofocus={autoFocus || undefined}
      aria-label="Add a tag"
      placeholder="Add tag..."
      size="xs"
      value={tag}
      onChange={(e) => {
        const { value } = e.target;
        drafts.update(eventId, 'tag', () => value);
        if (error) onClearError();
      }}
      onKeyDown={(e) => e.key === 'Enter' && onAdd()}
      error={Boolean(error)}
      style={{ flex: 1, minWidth: 0 }}
    />
  );
}

interface CommentComposerProps {
  drafts: AnnotationDrafts;
  eventId: string;
  error: string | null;
  saving: boolean;
  onClearError: () => void;
  onAdd: () => void;
}

function CommentComposer({ drafts, eventId, error, saving, onClearError, onAdd }: CommentComposerProps) {
  const comment = useAnnotationDraft(drafts, eventId, 'comment');
  return (
    <Box
      p="sm"
      style={{
        borderTop: '1px solid var(--mantine-color-dark-5)',
        background: 'var(--mantine-color-dark-7)',
      }}
    >
      <Stack gap="xs">
        <Textarea
          aria-label="Add a comment"
          placeholder="Add a comment (markdown supported)..."
          size="xs"
          value={comment}
          onChange={(e) => {
            const { value } = e.target;
            drafts.update(eventId, 'comment', () => value);
            if (error) onClearError();
          }}
          error={Boolean(error)}
          minRows={2}
          maxRows={6}
          autosize
          style={{ flex: 1 }}
        />
        {error && (
          <Text size="xs" c="red" role="alert">{error}</Text>
        )}
        <Group justify="flex-end">
          <Button
            size="xs"
            variant="filled"
            color="forensicBlue"
            onClick={onAdd}
            disabled={!comment.trim()}
            loading={saving}
          >
            Add Comment
          </Button>
        </Group>
      </Stack>
    </Box>
  );
}

// The event's tags, on Overview. Only an analyst tag can be removed here; an AI
// tag names its provenance.
function EventTags({
  tags,
  onRemove,
}: {
  tags: TagAnnotation[];
  onRemove: (tag: string) => void;
}) {
  return (
    <Group gap={4}>
      {tags.map((tag, index) => {
        const isAgentTag = tag.category === 'agent';
        const badge = (
          <Badge
            size="sm"
            variant="light"
            color={isAgentTag ? 'forensicBlue' : 'gray'}
            tabIndex={isAgentTag ? 0 : undefined}
            leftSection={isAgentTag ? <IconRobot size={11} /> : undefined}
            rightSection={!isAgentTag ? (
              <ActionIcon
                size="xs"
                variant="transparent"
                color="gray"
                onClick={() => onRemove(tag.name)}
                aria-label={`Remove tag ${tag.name}`}
              >
                <IconX size={10} />
              </ActionIcon>
            ) : undefined}
          >
            {tag.name}
          </Badge>
        );

        return isAgentTag ? (
          <Tooltip
            key={`${tag.category}:${tag.name}:${index}`}
            label={annotationProvenanceLabel('AI tag', tag.provenance)}
            multiline
            w={360}
            withArrow
            events={FOCUS_TOOLTIP_EVENTS}
          >
            {badge}
          </Tooltip>
        ) : (
          <Box key={`${tag.category}:${tag.name}:${index}`}>{badge}</Box>
        );
      })}
    </Group>
  );
}

// The suggested tags, one click from any tab. The dropdown stays in the pane's
// DOM: the narrow layout's evidence dialog sits above Mantine's portals.
function QuickTags({ tags, onAdd }: { tags: string[]; onAdd: (tag: string) => void }) {
  const [opened, setOpened] = useState(false);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const close = () => {
    setOpened(false);
    buttonRef.current?.focus();
  };
  return (
    <Popover
      opened={opened}
      onChange={setOpened}
      position="top-end"
      shadow="md"
      withArrow
      withinPortal={false}
      trapFocus
      returnFocus={false}
      closeOnEscape={false}
      transitionProps={{ duration: 0 }}
    >
      <Popover.Target>
        <Button
          ref={buttonRef}
          className="detail-quick-tags"
          size="xs"
          variant="default"
          leftSection={<IconTags size={14} />}
          disabled={tags.length === 0}
          onClick={() => setOpened((current) => !current)}
          aria-label="Quick tags"
          title="Quick tags"
          style={{ flexShrink: 0 }}
        >
          <span className="detail-quick-tags-label">Quick tags</span>
        </Button>
      </Popover.Target>
      {/* Escape closes this and goes no further: useKeyboard would close the
          details, and the evidence dialog itself. Mantine's closeOnEscape runs
          in the capture phase, which unmounts this before React can stop the
          key on its way up to them. */}
      <Popover.Dropdown
        p="xs"
        maw={280}
        onKeyDown={(keyEvent) => {
          if (keyEvent.key !== 'Escape') return;
          keyEvent.stopPropagation();
          close();
        }}
      >
        <Group gap={4}>
          {tags.map((tag) => (
            <Button
              key={tag}
              size="compact-xs"
              variant="outline"
              color="gray"
              style={{ borderStyle: 'dashed' }}
              onClick={() => {
                close();
                onAdd(tag);
              }}
            >
              {tag}
            </Button>
          ))}
        </Group>
      </Popover.Dropdown>
    </Popover>
  );
}

// Annotation writes can be rejected (a tag over 64 bytes, a comment over 10,000,
// a case that changed in another tab). Report why and tell the caller, so a
// typed draft is only cleared once the write succeeded.
async function saveAnnotation(
  write: () => void | Promise<void>,
  setError: (message: string | null) => void,
  fallbackMessage: string,
): Promise<boolean> {
  try {
    await write();
    setError(null);
    return true;
  } catch (error) {
    setError(error instanceof Error ? error.message : fallbackMessage);
    return false;
  }
}

export function DetailPane({
  event,
  showScanStatus = false,
  comparedHostnames,
  tagInputRef,
  autoFocusTag = false,
  onClose,
  onAddTag,
  onRemoveTag,
  onAddComment,
  onDeleteComment,
  onToggleBookmark,
  onSetCaseDisposition,
  onShowRelatedLocation,
  onShowRelatedTime,
  onShowRelatedElement,
  parentEvent,
  referenceTarget,
  onBack,
  onRevealInTimeline,
  onSelectRelatedEvent,
  onOpenProcesses,
  onShowInSystem,
  onShowImageInFileTree,
  onInvestigate,
  onOpenContextMenu,
}: DetailPaneProps) {
  // Drafts and tabs outlive the pane: a view switch or another row unmounts it.
  const memory = useDetailsMemory();
  const { drafts } = memory;
  const [activeTabsByEvent, setActiveTabsByEvent] = useState<Record<string, string | null>>(() => memory.tabs);
  useEffect(() => {
    memory.tabs = activeTabsByEvent;
  }, [memory, activeTabsByEvent]);
  const [savesByEvent, setSavesByEvent] = useState<SavesByEvent>({});
  const [copyStatus, setCopyStatus] = useState<'copied' | 'failed' | null>(null);
  const copyStatusTimerRef = useRef<number | null>(null);
  const eventKey = event?.event_id || '';
  // The saves of the shown event. The setters write to the event of the
  // render they come from, so a handler that is still awaiting its save when
  // the pane moved on reports to the event it was started for.
  const { saving: savingTag, error: tagError } = getSave(savesByEvent, eventKey, 'tag');
  const { saving: savingComment, error: commentError } = getSave(savesByEvent, eventKey, 'comment');
  const setSave = (field: keyof AnnotationDraft, update: Partial<SaveState>) => {
    setSavesByEvent((current) => updateSave(current, eventKey, field, update));
  };
  const setSavingTag = (saving: boolean) => setSave('tag', { saving });
  const setTagError = (error: string | null) => setSave('tag', { error });
  const setSavingComment = (saving: boolean) => setSave('comment', { saving });
  const setCommentError = (error: string | null) => setSave('comment', { error });
  const activeTab = (eventKey ? activeTabsByEvent[eventKey] : null) ?? 'overview';
  const referencesAvailable = hasReferences(event?.raw_references);
  const assessments = event?.ai_assessments || [];
  const assessmentsAvailable = assessments.length > 0;
  const visibleActiveTab = (
    (activeTab === 'refs' && !referencesAvailable)
    || (activeTab === 'assessments' && !assessmentsAvailable)
  ) ? 'overview' : activeTab;

  const handleActiveTabChange = useCallback((value: string | null) => {
    if (!eventKey) return;
    setActiveTabsByEvent((current) => {
      const otherEntries = Object.entries(current).filter(([id]) => id !== eventKey);
      return Object.fromEntries([
        ...otherEntries.slice(-49),
        [eventKey, value],
      ]);
    });
  }, [eventKey]);

  useEffect(() => {
    if (!onBack) return;

    const handleInspectorBack = (keyboardEvent: KeyboardEvent) => {
      if (!CLOSE_DETAIL_KEYS.includes(keyboardEvent.key)) return;
      const target = keyboardEvent.target as HTMLElement | null;
      // Other dialogs (Settings, the filters drawer, popovers) keep their
      // keys; the evidence dialog of narrow screens is the one holding this
      // pane.
      if (
        target?.closest(
          'input, textarea, select, button, a, [role="button"], [role="tab"], [role="menu"], [role="dialog"]:not([data-evidence-dialog]), [role="slider"], [role="separator"], [contenteditable="true"]',
        )
      ) {
        return;
      }
      keyboardEvent.preventDefault();
      keyboardEvent.stopPropagation();
      onBack();
    };

    document.addEventListener('keydown', handleInspectorBack, true);
    return () => document.removeEventListener('keydown', handleInspectorBack, true);
  }, [onBack]);

  const handleContextMenu = useCallback(
    (e: React.MouseEvent) => {
      if (!event || !onOpenContextMenu) return;
      const target = e.target as HTMLElement;
      if (target.closest('input, textarea, [contenteditable="true"]')) {
        return;
      }
      e.preventDefault();
      onOpenContextMenu(event, { x: e.clientX, y: e.clientY });
    },
    [event, onOpenContextMenu]
  );

  // A previous event's copy result does not belong to this one.
  useEffect(() => {
    setCopyStatus(null);
  }, [eventKey]);

  useEffect(() => () => {
    if (copyStatusTimerRef.current !== null) window.clearTimeout(copyStatusTimerRef.current);
  }, []);

  // Mantine's CopyButton shows nothing when the write fails, so the result is tracked here.
  // navigator.clipboard is undefined outside a secure context (plain HTTP on a non-loopback
  // host); reading writeText from it then throws inside the try block.
  const handleCopyDetails = async (text: string) => {
    let copied = true;
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      copied = false;
    }
    if (copyStatusTimerRef.current !== null) window.clearTimeout(copyStatusTimerRef.current);
    setCopyStatus(copied ? 'copied' : 'failed');
    copyStatusTimerRef.current = window.setTimeout(() => setCopyStatus(null), copied ? 2_000 : 5_000);
  };

  // A save can finish after the pane moved on: it clears the draft of the
  // event it was saved for.
  const handleAddTag = async () => {
    const eventId = eventKey;
    const tag = drafts.get(eventId, 'tag').trim();
    if (!tag || savingTag) return;
    setSavingTag(true);
    if (await saveAnnotation(() => onAddTag(tag), setTagError, 'Tag could not be saved')) {
      drafts.update(eventId, 'tag', (draft) => (draft.trim() === tag ? '' : draft));
    }
    setSavingTag(false);
  };

  const handleAddComment = async () => {
    const eventId = eventKey;
    const comment = drafts.get(eventId, 'comment').trim();
    if (!comment || savingComment) return;
    setSavingComment(true);
    if (await saveAnnotation(() => onAddComment(comment), setCommentError, 'Comment could not be saved')) {
      drafts.update(eventId, 'comment', (draft) => (draft.trim() === comment ? '' : draft));
    }
    setSavingComment(false);
  };

  // Stable while the event is, so the memoized comment cards keep their
  // Markdown. A failed deletion shows where a failed save does.
  const handleDeleteComment = useCallback((comment: Comment) => {
    if (!onDeleteComment) return;
    const setError = (error: string | null) => {
      setSavesByEvent((current) => updateSave(current, eventKey, 'comment', { error }));
    };
    void saveAnnotation(() => onDeleteComment(comment), setError, 'Comment could not be deleted');
  }, [eventKey, onDeleteComment]);

  if (!event) {
    return null;
  }

  const humanBookmarked = event.bookmark_categories?.includes('human') || false;
  const agentBookmarked = event.bookmark_categories?.includes('agent') || false;
  const agentBookmark = event.bookmarks?.find((bookmark) => bookmark.category === 'agent');
  const decision = currentCaseDecision(event.case_disposition);
  const tagDetails = eventTags(event);
  const parentPath = extractParentPath(event.entity);
  const hasDistinctParentPath = Boolean(parentPath && parentPath !== event.entity);
  const hasTimestamp = getEventTimeState(event) === 'timed';
  const source = event.source_file
    ? `${event.source_file}${event.source_line ? `:${event.source_line}` : ''}`
    : undefined;
  // An empty tab (no comments, a legacy record without raw JSON) would overwrite the clipboard
  // with nothing, so its button is disabled instead.
  const copyTab = visibleActiveTab || 'overview';
  const canCopy = hasDetailContent(event, copyTab);

  return (
    <Box
      onContextMenu={handleContextMenu}
      style={{
        display: 'flex',
        flexDirection: 'column',
        height: '100%',
        width: '100%',
        background: 'var(--mantine-color-dark-7)',
      }}
    >
      {/* Header */}
      <Box px="sm" py="xs" style={{ borderBottom: '1px solid var(--mantine-color-dark-5)' }}>
        <Group justify="space-between" align="flex-start">
          <Box style={{ flex: 1 }}>
            <Group gap="xs" align="center">
              {event.score > 0 && (
                <Badge 
                  size="md" 
                  variant="filled"
                  color={getThorScoreColor(event.score, 'token')}
                  style={{ fontWeight: 700 }}
                >
                  {Math.round(event.score)}
                </Badge>
              )}
              {event.thor_score !== undefined && (
                <Badge
                  size="sm"
                  variant="outline"
                  color="gray"
                  tt="none"
                  title={`THOR gave this event the score ${Math.round(event.thor_score)}. A muted rule of this case does not count: see the Reasons tab.`}
                >
                  {`THOR ${Math.round(event.thor_score)}`}
                </Badge>
              )}
              {event.record_kind === 'message' && (
                <Badge size="sm" variant="light" color="gray" tt="none">
                  Scan activity
                </Badge>
              )}
              <Text component="h2" size="sm" fw={600} m={0} lineClamp={2}>
                {event.title}
              </Text>
            </Group>
          </Box>
          <ActionIcon
            variant="subtle"
            color="gray"
            size="sm"
            onClick={onClose}
            aria-label="Close evidence details"
          >
            <IconX size={16} />
          </ActionIcon>
        </Group>
      </Box>

      {parentEvent && onBack ? (
        <Group
          gap="xs"
          px="sm"
          py={6}
          wrap="nowrap"
          style={{
            background: 'color-mix(in srgb, var(--mantine-color-forensicBlue-9) 22%, var(--mantine-color-dark-7))',
            borderBottom: '1px solid var(--mantine-color-dark-5)',
          }}
        >
          <Button
            size="compact-xs"
            variant="subtle"
            color="forensicBlue"
            leftSection={<IconArrowLeft size={13} />}
            onClick={onBack}
            title={parentEvent.title || parentEvent.entity || 'Previous event'}
            style={{ minWidth: 0, maxWidth: '48%', flexShrink: 1 }}
            styles={{
              label: {
                display: 'block',
                overflow: 'hidden',
                textOverflow: 'ellipsis',
              },
            }}
          >
            Back to {parentEvent.title || parentEvent.entity || 'previous event'}
          </Button>
          {referenceTarget ? (
            <Tooltip
              label={referenceTarget}
              multiline
              maw={360}
              withArrow
              events={FOCUS_TOOLTIP_EVENTS}
              styles={{ tooltip: { overflowWrap: 'anywhere' } }}
            >
              <Text
                size="xs"
                c="dimmed"
                ff="monospace"
                lineClamp={1}
                tabIndex={0}
                style={{ minWidth: 0, flex: 1 }}
              >
                via {referenceTarget}
              </Text>
            </Tooltip>
          ) : (
            <Box style={{ flex: 1 }} />
          )}
          {onRevealInTimeline ? (
            <Tooltip label="Select this event in the timeline" withArrow>
              <ActionIcon
                size="sm"
                variant="subtle"
                color="gray"
                onClick={() => onRevealInTimeline(event, referenceTarget)}
                aria-label="Reveal inspected event in timeline"
              >
                <IconExternalLink size={14} />
              </ActionIcon>
            </Tooltip>
          ) : null}
        </Group>
      ) : null}

      <Group
        gap={4}
        px="sm"
        py={5}
        // The pivots wrap: at the pane's default width a fourth one would be
        // cut off.
        wrap="wrap"
        style={{
          background: 'var(--mantine-color-dark-6)',
          borderBottom: '1px solid var(--mantine-color-dark-5)',
        }}
        {...tourAnchor('details-related')}
      >
        <Text size="xs" c="dimmed" mr={2} style={{ whiteSpace: 'nowrap' }}>Related:</Text>
        <Button
          size="compact-xs"
          variant="subtle"
          color="gray"
          leftSection={<IconFolder size={13} />}
          disabled={!hasDistinctParentPath}
          onClick={() => onShowRelatedLocation(parentPath)}
        >
          Location
        </Button>
        <Button
          size="compact-xs"
          variant="subtle"
          color="gray"
          leftSection={<IconClock size={13} />}
          disabled={!hasTimestamp}
          onClick={() => onShowRelatedTime(event.ts)}
        >
          ±30 min
        </Button>
        <Button
          size="compact-xs"
          variant="subtle"
          color="gray"
          leftSection={<IconSearch size={13} />}
          disabled={!event.entity.trim()}
          onClick={() => onShowRelatedElement(event.entity)}
        >
          Entity
        </Button>
        {onShowInSystem && systemTreeTabOf(event) ? (
          <Button
            size="compact-xs"
            variant="subtle"
            color="gray"
            leftSection={<IconBinaryTree size={13} />}
            title="Show where this is in the process, file system or registry tree of its system"
            onClick={onShowInSystem}
          >
            System
          </Button>
        ) : null}
        {onInvestigate ? (
          <Button
            size="compact-xs"
            variant="subtle"
            color="gray"
            leftSection={<IconRobot size={13} />}
            title="Let an AI agent investigate this event: the time around it, its folder, its account and its rules elsewhere in the case"
            onClick={onInvestigate}
          >
            Investigate
          </Button>
        ) : null}
      </Group>

      {/* Tabs: only the shown one is built. Typed drafts and the tab choice live
          in the pane, so they survive a tab switch; open sections and resolved
          references inside a tab do not. */}
      <Tabs
        value={visibleActiveTab}
        onChange={handleActiveTabChange}
        keepMounted={false}
        variant="default"
        styles={{
          root: { display: 'flex', flexDirection: 'column', flex: 1, minHeight: 0 },
          // The tabs wrap: a sideways scroll would hide Reasons and Raw JSON
          // at the pane's default width, with nothing showing they are there.
          list: {
            background: 'var(--mantine-color-dark-6)',
            borderBottom: 'none',
            flex: 1,
            flexWrap: 'wrap',
            minWidth: 0,
          },
          tab: {
            flex: '0 0 auto',
            fontSize: 12,
            padding: '6px 8px',
            whiteSpace: 'nowrap',
          },
          panel: {
            flex: 1,
            minHeight: 0,
          },
        }}
      >
        <Group justify="space-between" align="flex-start" gap={0} pr={4} wrap="nowrap">
          <Tabs.List {...tourAnchor('details-tabs')}>
            <Tabs.Tab value="overview">Overview</Tabs.Tab>
            {assessmentsAvailable ? (
              <Tabs.Tab
                value="assessments"
                leftSection={<IconRobot size={12} />}
                rightSection={(
                  <Badge
                    size="xs"
                    variant="filled"
                    color="forensicBlue"
                    style={{ minWidth: 18, height: 18, padding: 0 }}
                  >
                    {assessments.length}
                  </Badge>
                )}
              >
                Assessments
              </Tabs.Tab>
            ) : null}
            <Tabs.Tab 
              value="comments"
              leftSection={<IconMessageCircle size={12} />}
              rightSection={
                event.comments && event.comments.length > 0 ? (
                  <Badge size="xs" variant="filled" color="forensicBlue" style={{ minWidth: 18, height: 18, padding: 0 }}>
                    {event.comments.length}
                  </Badge>
                ) : null
              }
            >
              Comments
            </Tabs.Tab>
            <Tabs.Tab value="subject">Subject</Tabs.Tab>
            <Tabs.Tab value="reasons">Reasons</Tabs.Tab>
            {referencesAvailable && <Tabs.Tab value="refs">Refs</Tabs.Tab>}
            <Tabs.Tab value="raw">Raw JSON</Tabs.Tab>
          </Tabs.List>

          <Tooltip
            label={!canCopy
              ? 'Nothing to copy on this tab'
              : copyStatus === 'copied' ? 'Copied!' : copyStatus === 'failed' ? 'Copy failed' : 'Copy'}
            withArrow
            position="left"
          >
            <span style={{ display: 'flex' }}>
              <ActionIcon
                variant="subtle"
                color={copyStatus === 'copied' ? 'forensicGreen' : copyStatus === 'failed' ? 'red' : 'gray'}
                size="sm"
                disabled={!canCopy}
                onClick={() => void handleCopyDetails(getDetailContent(event, copyTab))}
                aria-label={copyStatus === 'copied' ? 'Copied evidence details' : 'Copy evidence details'}
              >
                {copyStatus === 'copied' ? <IconCheck size={14} /> : <IconCopy size={14} />}
              </ActionIcon>
            </span>
          </Tooltip>
        </Group>
        {copyStatus === 'failed' && (
          <Text size="xs" c="red" role="alert" px="sm" py={4}>
            The details could not be copied automatically. Select and copy them manually.
          </Text>
        )}

        <GuardedTabPanel value="overview" resetKey={eventKey} plainText={() => getDetailContent(event, 'overview')}>
          <ScrollArea h="100%" p="xs" scrollbarSize={6}>
            {showScanStatus ? <SourceScanStatus event={event} /> : null}
            <OverviewDetails
              score={event.score}
              objectType={event.object_type}
              time={formatEventTime(event)}
              timeKind={event.time_kind}
              timeBasis={event.time_basis}
              observedAt={event.observed_at ? formatUtcDateTime(event.observed_at) : undefined}
              hostname={event.hostname}
              comparedHostnames={comparedHostnames}
              level={event.level}
              module={event.module}
              scanId={event.scan_id}
              recordKind={event.record_kind}
              source={source}
              entity={event.entity}
              objectId={event.object_id}
              rawSubject={event.raw_object}
              verdict={assessmentsAvailable ? (
                <AIVerdictSummary
                  assessments={assessments}
                  onShowAssessments={() => handleActiveTabChange('assessments')}
                />
              ) : null}
              tags={tagDetails.length > 0 ? (
                <EventTags
                  tags={tagDetails}
                  onRemove={(tag) => void saveAnnotation(() => onRemoveTag(tag), setTagError, 'Tag could not be removed')}
                />
              ) : null}
              context={event.object_type.trim().toLowerCase() === 'process' ? (
                <>
                  <ProcessTreeSection
                    key={`tree:${eventKey}`}
                    eventId={event.event_id}
                    onSelectEvent={onSelectRelatedEvent}
                    onOpenProcesses={onOpenProcesses}
                  />
                  <ProcessFactsSection
                    key={`facts:${eventKey}`}
                    eventId={event.event_id}
                    onSelectEvent={onSelectRelatedEvent}
                    onShowInTimeline={onShowRelatedElement}
                    onShowInFileTree={onShowImageInFileTree}
                  />
                </>
              ) : null}
            />
          </ScrollArea>
        </GuardedTabPanel>

        {assessmentsAvailable ? (
          <GuardedTabPanel value="assessments" resetKey={eventKey} plainText={() => getDetailContent(event, 'assessments')}>
            <ScrollArea h="100%" p="sm" scrollbarSize={6}>
              <AIAssessmentCards
                assessments={assessments}
                currentEventId={event.event_id}
                onSelectEvent={onSelectRelatedEvent}
              />
            </ScrollArea>
          </GuardedTabPanel>
        ) : null}

        <GuardedTabPanel value="comments" resetKey={eventKey}>
          <Box style={{ display: 'flex', flexDirection: 'column', height: '100%' }}>
            <ScrollArea style={{ flex: 1 }} p="sm" scrollbarSize={6}>
              {assessmentsAvailable ? (
                <RoleAlert
                  color="forensicBlue"
                  variant="light"
                  icon={<IconRobot size={16} />}
                  mb="sm"
                  role="note"
                >
                  <Group justify="space-between" align="center" gap="xs" wrap="wrap">
                    <Text size="xs">
                      Comments are free-form notes. This event also has{' '}
                      {assessments.length} structured AI assessment
                      {assessments.length === 1 ? '' : 's'}.
                    </Text>
                    <Button
                      size="compact-xs"
                      variant="subtle"
                      color="forensicBlue"
                      onClick={() => handleActiveTabChange('assessments')}
                    >
                      View Assessments
                    </Button>
                  </Group>
                </RoleAlert>
              ) : null}
              {event.comments && event.comments.length > 0 ? (
                <Stack gap="md">
                  {event.comments.map((comment) => (
                    <CommentCard
                      key={comment.id}
                      comment={comment}
                      currentEventId={event.event_id}
                      onSelectRelatedEvent={onSelectRelatedEvent}
                      onDelete={onDeleteComment && canDeleteComment(comment) ? handleDeleteComment : undefined}
                    />
                  ))}
                </Stack>
              ) : (
                <Box
                  p="xl"
                  style={{
                    display: 'flex',
                    flexDirection: 'column',
                    alignItems: 'center',
                    justifyContent: 'center',
                    minHeight: 200,
                    color: 'var(--mantine-color-dark-3)',
                  }}
                >
                  <IconMessageCircle size={48} style={{ marginBottom: 16, opacity: 0.3 }} />
                  <Text size="sm" c="dimmed">
                    No free-form comments yet
                  </Text>
                </Box>
              )}
            </ScrollArea>

            {/* Comment input */}
            <CommentComposer
              drafts={drafts}
              eventId={eventKey}
              error={commentError}
              saving={savingComment}
              onClearError={() => setCommentError(null)}
              onAdd={handleAddComment}
            />
          </Box>
        </GuardedTabPanel>

        {/* Keyed by event: the open sections and reference lookups are the
            views' own state, so another event shown on the same tab starts
            without them. A reload of the shown event keeps them. */}
        <GuardedTabPanel value="subject" resetKey={eventKey} plainText={() => getDetailContent(event, 'subject')}>
          <ScrollArea h="100%" p="xs" scrollbarSize={6}>
            <SubjectDetails key={eventKey} raw={event.raw_object} />
          </ScrollArea>
        </GuardedTabPanel>

        <GuardedTabPanel value="reasons" resetKey={eventKey} plainText={() => getDetailContent(event, 'reasons')}>
          <ScrollArea h="100%" p="xs" scrollbarSize={6}>
            <ReasonsDetails key={eventKey} raw={event.raw_reasons} host={event.hostname} />
          </ScrollArea>
        </GuardedTabPanel>

        {referencesAvailable && (
          <GuardedTabPanel value="refs" resetKey={eventKey} plainText={() => getDetailContent(event, 'refs')}>
            <ScrollArea h="100%" p="xs" scrollbarSize={6}>
              <ReferencesDetails
                key={eventKey}
                raw={event.raw_references}
                onSelectEvent={onSelectRelatedEvent}
              />
            </ScrollArea>
          </GuardedTabPanel>
        )}

        <GuardedTabPanel value="raw" resetKey={eventKey} plainText={() => getDetailContent(event, 'raw')}>
          <ScrollArea h="100%" p="sm" scrollbarSize={6}>
            {event.raw_record ? (
              <RawRecordView raw={event.raw_record} />
            ) : (
              <Alert color="gray" variant="light">
                Raw JSON is not available for this legacy case. Re-import the original log to preserve complete records.
              </Alert>
            )}
          </ScrollArea>
        </GuardedTabPanel>
      </Tabs>

      {/* Annotation controls */}
      <Box
        className="detail-tag-footer"
        px="sm"
        py="xs"
        style={{ borderTop: '1px solid var(--mantine-color-dark-5)' }}
        {...tourAnchor('details-annotate')}
      >
        <Group gap="xs" wrap="nowrap">
          <TagComposer
            drafts={drafts}
            eventId={eventKey}
            inputRef={tagInputRef}
            autoFocus={autoFocusTag}
            error={tagError}
            onClearError={() => setTagError(null)}
            onAdd={handleAddTag}
          />
          <Button
            size="xs"
            variant="filled"
            color="forensicBlue"
            onClick={handleAddTag}
            loading={savingTag}
            style={{ flexShrink: 0 }}
          >
            Add
          </Button>
          <QuickTags
            tags={SUGGESTED_TAGS.filter((tag) => !event.tags?.includes(tag))}
            onAdd={(tag) => void saveAnnotation(() => onAddTag(tag), setTagError, 'Tag could not be saved')}
          />
          {onSetCaseDisposition && (
            <CaseVerdictMenu
              decision={decision}
              onChange={(next) => void saveAnnotation(
                () => onSetCaseDisposition(next),
                setTagError,
                'Verdict could not be saved',
              )}
            >
              {(buttonRef) => (
                <Button
                  ref={buttonRef}
                  className="detail-verdict"
                  size="xs"
                  variant={decision ? 'light' : 'default'}
                  color={decision ? VERDICT_COLORS[`${decision.disposition}:${decision.reason}`] || 'gray' : undefined}
                  leftSection={<IconGavel size={14} />}
                  aria-label={decision ? `Verdict: ${caseDecisionLabel(decision)}` : 'Verdict'}
                  title={decision ? caseDecisionLabel(decision) : 'Confirm or dismiss this event in the case'}
                  style={{ flexShrink: 0 }}
                >
                  <span className="detail-verdict-label">{decision ? caseDecisionLabel(decision) : 'Verdict'}</span>
                </Button>
              )}
            </CaseVerdictMenu>
          )}
          {agentBookmarked && (
            <Tooltip
              label={annotationProvenanceLabel('AI bookmark', agentBookmark?.provenance)}
              multiline
              w={360}
              withArrow
              events={FOCUS_TOOLTIP_EVENTS}
            >
              <Badge size="sm" variant="light" color="forensicBlue" leftSection={<IconRobot size={12} />} tabIndex={0}>
                AI
              </Badge>
            </Tooltip>
          )}
          <Tooltip label={humanBookmarked ? 'Remove your bookmark' : 'Bookmark as analyst'}>
            <ActionIcon
              variant={humanBookmarked ? 'filled' : 'subtle'}
              color={humanBookmarked ? 'forensicGreen' : 'gray'}
              size={30}
              onClick={onToggleBookmark}
              aria-label={humanBookmarked ? 'Remove human bookmark' : 'Add human bookmark'}
            >
              {humanBookmarked ? <IconStarFilled size={16} /> : <IconStar size={16} />}
            </ActionIcon>
          </Tooltip>
        </Group>
        {tagError && (
          <Text size="xs" c="red" role="alert" mt="xs">{tagError}</Text>
        )}
      </Box>
    </Box>
  );
}
