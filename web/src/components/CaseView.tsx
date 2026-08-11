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
  ScrollArea,
  SegmentedControl,
  Stack,
  Text,
  Tooltip,
  UnstyledButton,
} from '@mantine/core';
import {
  IconAlertCircle,
  IconArrowDown,
  IconChevronDown,
  IconDownload,
  IconFileTypeCsv,
  IconFileTypeHtml,
  IconMessageCircle,
  IconRefresh,
  IconRobot,
  IconStarFilled,
  IconTag,
  IconUser,
} from '@tabler/icons-react';
import * as api from '../api/client';
import type {
  AnnotationCategory,
  BookmarkAnnotation,
  CaseAnnotationType,
  CaseEvent,
  Comment,
  EventDetail,
  EventSummary,
  TagAnnotation,
} from '../api/types';
import { getObjectTypeColor } from '../theme';
import { getCommentDisplayText } from '../utils/annotationPresentation';
import { getEventTimeState } from '../utils/eventTime';
import { getThorScoreBand, type ThorScoreBand } from '../utils/thorScore';
import { EvidenceDisclosure } from './EvidenceDisclosure';

type CaseTypeFilter = 'all' | CaseAnnotationType;

interface CaseViewProps {
  selectedEventId: string | null;
  refreshVersion: number;
  onSelectEvent: (event: EventSummary) => void;
  onOpenContextMenu?: (event: CaseEvent, position: { x: number; y: number }) => void;
}

const PAGE_SIZE = 50;
const ALL_ANNOTATION_TYPES: CaseAnnotationType[] = ['comment', 'tag', 'bookmark'];
const ALL_CATEGORIES: AnnotationCategory[] = ['human', 'agent'];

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

function CommentBlock({
  comment,
  currentEventId,
  onSelectEvent,
}: {
  comment: Comment;
  currentEventId: string;
  onSelectEvent: (event: EventDetail) => void;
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
      <Text size="sm" c="gray.1" style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>
        {getCommentDisplayText(comment)}
      </Text>
      {isAgent ? (
        <EvidenceDisclosure
          provenance={comment.provenance}
          currentEventId={currentEventId}
          onSelectEvent={onSelectEvent}
        />
      ) : null}
    </Box>
  );
}

function CaseEventCard({
  event,
  selected,
  typeFilter,
  categories,
  onSelect,
  onSelectRelatedEvent,
  onOpenContextMenu,
}: {
  event: CaseEvent;
  selected: boolean;
  typeFilter: CaseTypeFilter;
  categories: AnnotationCategory[];
  onSelect: () => void;
  onSelectRelatedEvent: (event: EventDetail) => void;
  onOpenContextMenu?: (position: { x: number; y: number }) => void;
}) {
  const comments = visibleComments(event, typeFilter, categories);
  const tags = visibleTags(event, typeFilter, categories);
  const bookmarks = visibleBookmarks(event, typeFilter, categories);
  const visibleCategories = new Set<AnnotationCategory>([
    ...comments.map((comment) => comment.category),
    ...tags.map((tag) => tag.category),
    ...bookmarks.map((bookmark) => bookmark.category),
  ]);
  const accent = visibleCategories.size > 1
    ? 'linear-gradient(180deg, var(--mantine-color-forensicGreen-5) 0 50%, var(--mantine-color-forensicBlue-5) 50% 100%)'
    : visibleCategories.has('agent')
      ? 'var(--mantine-color-forensicBlue-5)'
      : 'var(--mantine-color-forensicGreen-5)';

  return (
    <Box
      onContextMenu={(contextMenuEvent) => {
        if (!onOpenContextMenu) return;
        contextMenuEvent.preventDefault();
        onOpenContextMenu({ x: contextMenuEvent.clientX, y: contextMenuEvent.clientY });
      }}
      style={{
        position: 'relative',
        overflow: 'hidden',
        border: selected
          ? '1px solid var(--mantine-color-forensicBlue-4)'
          : '1px solid var(--mantine-color-dark-5)',
        borderRadius: 'var(--mantine-radius-sm)',
        background: selected
          ? 'color-mix(in srgb, var(--mantine-color-forensicBlue-9) 22%, var(--mantine-color-dark-7))'
          : 'var(--mantine-color-dark-7)',
        boxShadow: selected ? '0 0 18px rgba(18, 205, 244, 0.12)' : undefined,
        contentVisibility: 'auto',
        containIntrinsicSize: '0 180px',
      }}
    >
      <Box
        aria-hidden="true"
        style={{ position: 'absolute', inset: '0 auto 0 0', width: 3, background: accent }}
      />

      <UnstyledButton
        onClick={onSelect}
        aria-label={`Open case event ${event.title || event.entity || 'Untitled event'}`}
        aria-pressed={selected}
        style={{ display: 'block', width: '100%', color: 'inherit', textAlign: 'left' }}
      >
        <Group
          justify="space-between"
          wrap="nowrap"
          px="md"
          py="xs"
          style={{ borderBottom: '1px solid var(--mantine-color-dark-5)', cursor: 'pointer' }}
        >
          <Group gap="xs" wrap="nowrap" style={{ minWidth: 0 }}>
            {event.score > 0 && (
              <Badge size="sm" variant="filled" color={scoreColor(event.score)}>
                {Math.round(event.score)}
              </Badge>
            )}
            <Badge
              size="xs"
              variant="outline"
              style={{ color: getObjectTypeColor(event.object_type), flexShrink: 0 }}
            >
              {event.object_type}
            </Badge>
            <Text size="sm" fw={650} truncate>
              {event.title || event.entity || 'Untitled event'}
            </Text>
          </Group>
          {bookmarks.length > 0 && (
            <Tooltip label={`${bookmarks.length} visible bookmark${bookmarks.length === 1 ? '' : 's'}`}>
              <IconStarFilled
                size={17}
                color="var(--mantine-color-forensicYellow-4)"
                style={{ flexShrink: 0 }}
              />
            </Tooltip>
          )}
        </Group>
      </UnstyledButton>

      <Stack gap="xs" p="sm" onClick={onSelect} style={{ cursor: 'pointer' }}>
        {comments.map((comment) => (
          <CommentBlock
            key={comment.id}
            comment={comment}
            currentEventId={event.event_id}
            onSelectEvent={onSelectRelatedEvent}
          />
        ))}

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
    </Box>
  );
}

export function CaseView({
  selectedEventId,
  refreshVersion,
  onSelectEvent,
  onOpenContextMenu,
}: CaseViewProps) {
  const [typeFilter, setTypeFilter] = useState<CaseTypeFilter>('all');
  const [categories, setCategories] = useState<AnnotationCategory[]>(ALL_CATEGORIES);
  const [events, setEvents] = useState<CaseEvent[]>([]);
  const [total, setTotal] = useState(0);
  const [hasMore, setHasMore] = useState(false);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [retryVersion, setRetryVersion] = useState(0);
  const viewportRef = useRef<HTMLDivElement>(null);
  const requestIdRef = useRef(0);
  const pageAbortRef = useRef<AbortController | null>(null);
  const loadingMoreRef = useRef(false);

  const queryTypes = useMemo(
    () => typeFilter === 'all' ? ALL_ANNOTATION_TYPES : [typeFilter],
    [typeFilter],
  );
  const filterKey = `${queryTypes.join(',')}|${categories.join(',')}|${refreshVersion}|${retryVersion}`;

  useEffect(() => {
    const requestId = requestIdRef.current + 1;
    requestIdRef.current = requestId;
    pageAbortRef.current?.abort();
    loadingMoreRef.current = false;
    setLoadingMore(false);

    if (categories.length === 0) {
      setEvents([]);
      setTotal(0);
      setHasMore(false);
      setError(null);
      setLoading(false);
      return;
    }

    const controller = new AbortController();
    pageAbortRef.current = controller;
    setLoading(true);
    setError(null);
    api.getCaseEvents({
      types: queryTypes,
      categories,
      limit: PAGE_SIZE,
      offset: 0,
    }, controller.signal).then((data) => {
      if (controller.signal.aborted || requestId !== requestIdRef.current) return;
      setEvents(data.events || []);
      setTotal(data.total || 0);
      setHasMore(data.has_more);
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
    const controller = new AbortController();
    pageAbortRef.current = controller;
    loadingMoreRef.current = true;
    setLoadingMore(true);
    try {
      const data = await api.getCaseEvents({
        types: queryTypes,
        categories,
        limit: PAGE_SIZE,
        offset: events.length,
      }, controller.signal);
      if (controller.signal.aborted) return;
      setEvents((current) => {
        const existingIDs = new Set(current.map((event) => event.event_id));
        return [...current, ...(data.events || []).filter((event) => !existingIDs.has(event.event_id))];
      });
      setTotal(data.total || 0);
      setHasMore(data.has_more);
    } catch (loadError) {
      if (controller.signal.aborted) return;
      setError(loadError instanceof Error ? loadError.message : 'Failed to load older case events');
    } finally {
      loadingMoreRef.current = false;
      if (!controller.signal.aborted) setLoadingMore(false);
    }
  }, [categories, events.length, hasMore, loading, queryTypes]);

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
        </Group>

        <Group gap="sm">
          <Text size="xs" c="dimmed" ff="monospace">
            {loading && events.length === 0 ? 'Loading…' : `${total.toLocaleString()} case item${total === 1 ? '' : 's'}`}
          </Text>
          <Group gap={4} visibleFrom="sm">
            <Text size="xs" c="dimmed">Newest first</Text>
            <IconArrowDown size={13} color="var(--mantine-color-dark-2)" />
          </Group>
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
                href={api.getCaseExportURL('csv', { types: queryTypes, categories })}
                leftSection={<IconFileTypeCsv size={16} />}
              >
                Export CSV
              </Menu.Item>
              <Menu.Item
                component="a"
                href={api.getCaseExportURL('html', { types: queryTypes, categories })}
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

      <ScrollArea viewportRef={viewportRef} style={{ flex: 1 }} scrollbarSize={8}>
        {loading && events.length === 0 ? (
          <Center mih={320}><Loader size="sm" color="forensicBlue" /></Center>
        ) : events.length === 0 ? (
          <Center mih={360} px="lg">
            <Stack gap="xs" align="center" ta="center">
              <IconMessageCircle size={30} color="var(--mantine-color-dark-3)" />
              <Text size="sm" fw={650}>
                {categories.length === 0 ? 'No author selected' : 'No case items found'}
              </Text>
              <Text size="xs" c="dimmed" maw={420}>
                {categories.length === 0
                  ? 'Select Human, AI, or both to show their annotations.'
                  : 'Events appear here after they receive a comment, tag, or bookmark.'}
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

                {group.events.map((event, index) => (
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
                          background: 'var(--mantine-color-forensicBlue-7)',
                        }}
                      />
                      <Box
                        aria-hidden="true"
                        style={{
                          position: 'absolute',
                          top: 24,
                          left: '50%',
                          width: 8,
                          height: 8,
                          transform: 'translate(-50%, -50%)',
                          borderRadius: '50%',
                          background: 'var(--mantine-color-forensicBlue-3)',
                          boxShadow: '0 0 10px rgba(18, 205, 244, 0.36)',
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
                          background: 'var(--mantine-color-forensicBlue-7)',
                        }}
                      />
                    </Box>
                    <Box pb="sm" pl="xs">
                      <CaseEventCard
                        event={event}
                        selected={event.event_id === selectedEventId}
                        typeFilter={typeFilter}
                        categories={categories}
                        onSelect={() => onSelectEvent(event)}
                        onSelectRelatedEvent={onSelectEvent}
                        onOpenContextMenu={onOpenContextMenu
                          ? (position) => onOpenContextMenu(event, position)
                          : undefined}
                      />
                    </Box>
                  </Box>
                ))}
              </Box>
            ))}

            {loadingMore && <Center py="md"><Loader size="xs" color="forensicBlue" /></Center>}
            {!hasMore && events.length > 0 && (
              <Center py="lg">
                <Text size="xs" c="dimmed" ff="monospace">Beginning of annotated case evidence</Text>
              </Center>
            )}
          </Box>
        )}
      </ScrollArea>
    </Box>
  );
}
