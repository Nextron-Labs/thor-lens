import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { useLocalStorage } from '@mantine/hooks';
import { Alert, Box, TextInput, Text, Checkbox, Stack, Group, Button, SegmentedControl, ScrollArea, Slider, Collapse, Badge, ActionIcon, Tooltip, CloseButton, Loader, UnstyledButton, VisuallyHidden } from '@mantine/core';
import { IconAlertTriangle, IconSearch, IconFlame, IconFilter, IconChevronDown, IconChevronRight, IconTrash, IconBookmark, IconTag, IconRefresh, IconMessageCircle, IconRobot, IconUser, IconArrowMerge } from '@tabler/icons-react';
import type { Filters } from '../hooks/useAppState';
import type { AnnotationCategory, ExclusionFilter, ScanState, TagOrigin } from '../api/types';
import { getComparisonHostnameColor } from '../theme';
import { NO_TIMELINE_TIME_KINDS } from '../utils/caseCoverage';
import { exclusionOrigin } from '../utils/exclusionMatches';
import { hasMeaningfulFacetValue } from '../utils/facets';
import { formatMinScore, getThorScoreBand, scoreBandColor, THOR_SCORE_BANDS } from '../utils/thorScore';
import { TagMergeDialog } from './TagMergeDialog';
import { canonicalTimeKind, mergeTimeKindCounts, timeKindLabel, timeKindRawValues } from '../utils/timeKind';

// Truncate string in the middle, showing start and end
function truncateMiddle(str: string, maxLength: number = 40): string {
  if (!str || str.length <= maxLength) return str;
  const half = Math.floor((maxLength - 3) / 2);
  return str.slice(0, half) + '...' + str.slice(-half);
}

interface FiltersPanelProps {
  filters: Filters;
  objectTypeCounts: Record<string, number>;
  objectTypeCountsLoading: boolean;
  facetCountsLoading: boolean;
  facetCountsError: string | null;
  timeKindCounts: Record<string, number>;
  timeBasisCounts: Record<string, number>;
  recordKindCounts: Record<string, number>;
  assessmentRoleAvailable: boolean;
  tagCounts: Record<string, number>;
  // Who added each tag. A tag without an entry shows no origin.
  tagOrigins?: Record<string, TagOrigin>;
  hostnames: string[];
  hostnameCounts: Record<string, number>;
  scanStateCounts: Record<string, number>;
  comparedHostnames: string[];
  exclusionFilters: ExclusionFilter[];
  // Each new number, from the scope bar's hidden-rows count, opens the
  // Exclusions section and moves the focus to it.
  exclusionsRevealRequest?: number;
  searchInputRef: React.RefObject<HTMLInputElement>;
  // The enclosing drawer focuses the search box when it opens.
  autoFocusSearch?: boolean;
  onFiltersChange: (filters: Filters) => void;
  // Applies a search text at once. The search box calls it after a pause in
  // typing, on Enter and when it loses the focus.
  onSearchChange: (search: string) => void;
  // Enter with nothing new typed: searches again.
  onSearch: () => void;
  onRefresh: () => void;
  onRetryFacetCounts: () => void;
  refreshing: boolean;
  onRemoveExclusionFilter: (id: number) => void;
  // Merges the tags named in sources into target; rejects with the reason.
  // Without it the Tags section offers no merge.
  onMergeTags?: (sources: string[], target: string) => Promise<void>;
}

// One Min score shortcut at the start of each score band.
const MIN_SCORE_SHORTCUTS = THOR_SCORE_BANDS.map(({ band, label, min }, index) => ({
  value: min,
  band,
  description: band === 'unscored'
    ? `Minimum score ${min}+: everything`
    : index === THOR_SCORE_BANDS.length - 1
      ? `Minimum score ${min}+: ${label}`
      : `Minimum score ${min}+: ${label} and above`,
}));

const ANNOTATION_ORIGIN_GROUPS = [
  { category: 'human', label: 'Human', color: 'forensicGreen', icon: IconUser },
  { category: 'agent', label: 'AI', color: 'forensicBlue', icon: IconRobot },
] as const;

const TIME_BASIS_LABELS: Record<string, { label: string; description: string }> = {
  occurrence: {
    label: 'Occurred activity',
    description: 'A timestamp that describes when an activity happened.',
  },
  artifact: {
    label: 'Artifact timestamp',
    description: 'A timestamp stored on or derived from a forensic artifact.',
  },
  scheduled: {
    label: 'Scheduled activity',
    description: 'A planned future time, such as a scheduled task next run.',
  },
  none: {
    label: 'No timeline time',
    description: 'The record has no incident or artifact timestamp suitable for timeline placement. A THOR observation time may still be available.',
  },
  '(empty)': {
    label: 'Legacy / unknown',
    description: 'This older case does not record timestamp semantics.',
  },
};

const RECORD_KIND_LABELS: Record<string, { label: string; description: string }> = {
  assessment: {
    label: 'Assessment evidence',
    description: 'An object assessed by THOR.',
  },
  message: {
    label: 'Scan activity',
    description: 'A message about the scan itself, not an incident-timeline event.',
  },
  diagnostic: {
    label: 'Import diagnostics',
    description: 'A source record retained because it could not be normalized completely.',
  },
  '(empty)': {
    label: 'Legacy record',
    description: 'This older case does not record the source role.',
  },
};

const SCAN_STATE_LABELS: Record<ScanState, { label: string; description: string }> = {
  receiving: {
    label: 'Receiving',
    description: 'THOR Lens is still receiving data for the source scan. Additional findings may appear.',
  },
  complete: {
    label: 'Complete',
    description: 'THOR Lens observed a reliable completion indication for the source scan.',
  },
  partial: {
    label: 'Partial',
    description: 'Receiving has ended without enough evidence to treat the source scan as complete.',
  },
  unknown: {
    label: 'Unknown',
    description: 'The available data is not sufficient to determine the source scan state.',
  },
};

function facetEntries(
  counts: Record<string, number>,
  selected: string[],
): Array<readonly [string, number]> {
  return [...new Set([...Object.keys(counts), ...selected])]
    .map((value) => [value, counts[value] || 0] as const)
    .sort((left, right) => right[1] - left[1] || left[0].localeCompare(right[0]));
}

// The selection with the value added or removed.
function toggleValue<Value>(selected: Value[], value: Value, checked: boolean): Value[] {
  return checked ? [...selected, value] : selected.filter((current) => current !== value);
}

// A collapsible filter section; its header counts the selected values.
function FacetSection({
  title,
  icon,
  expanded,
  onToggle,
  count,
  countColor = 'forensicBlue',
  onClear,
  sectionRef,
  onOpened,
  children,
}: {
  title: string;
  icon?: ReactNode;
  expanded: boolean;
  onToggle: () => void;
  count: number;
  countColor?: string;
  // Offers a Clear button below the section while it counts a selection.
  onClear?: () => void;
  sectionRef?: React.Ref<HTMLDivElement>;
  // Called once the section has finished opening.
  onOpened?: () => void;
  children: ReactNode;
}) {
  return (
    <Box ref={sectionRef}>
      <UnstyledButton
        w="100%"
        mb="xs"
        onClick={onToggle}
        aria-expanded={expanded}
      >
        <Group gap="xs">
          {expanded ? (
            <IconChevronDown size={14} style={{ color: 'var(--mantine-color-dimmed)' }} />
          ) : (
            <IconChevronRight size={14} style={{ color: 'var(--mantine-color-dimmed)' }} />
          )}
          {icon}
          <Text size="xs" fw={600} c="dimmed" tt="uppercase">
            {title}
          </Text>
          {count > 0 && (
            <Badge size="xs" variant="filled" color={countColor}>
              {count}
            </Badge>
          )}
        </Group>
      </UnstyledButton>
      <Collapse in={expanded} onTransitionEnd={() => { if (expanded) onOpened?.(); }}>
        {children}
        {onClear && count > 0 && (
          <Button
            variant="subtle"
            size="xs"
            color="gray"
            mt="xs"
            onClick={onClear}
          >
            Clear
          </Button>
        )}
      </Collapse>
    </Box>
  );
}

type FacetMode = 'include' | 'exclude';

const FACET_MODES = [
  { label: 'Include', value: 'include' },
  { label: 'Exclude', value: 'exclude' },
];

function IncludeExcludeToggle({
  label,
  value,
  onChange,
  mb = 'xs',
}: {
  label: string;
  value: FacetMode;
  onChange: (mode: FacetMode) => void;
  mb?: 'xs' | number;
}) {
  return (
    <Group justify="space-between" align="center" mb={mb}>
      <Text size="xs" c="dimmed" fw={600}>
        {label}
      </Text>
      <SegmentedControl
        value={value}
        onChange={(mode) => onChange(mode as FacetMode)}
        data={FACET_MODES}
        size="xs"
        color="forensicBlue"
      />
    </Group>
  );
}

// One checkbox per value, with its count. A value with labels shows its label
// and describes itself in a tooltip; a value without, which can be long, may
// wrap its count onto the next line.
function FacetCheckboxList<Value extends string>({
  entries,
  selected,
  labels,
  disabled,
  color,
  formatCount = (count) => count.toLocaleString(),
  marker,
  onToggle,
}: {
  entries: ReadonlyArray<readonly [Value, number]>;
  selected: Value[];
  labels?: Record<string, { label: string; description: string }>;
  disabled?: boolean;
  color?: (value: Value) => string;
  formatCount?: (count: number) => string;
  // Shown before a value's text.
  marker?: (value: Value) => ReactNode;
  onToggle: (value: Value, checked: boolean) => void;
}) {
  return (
    <Stack gap={4}>
      {entries.map(([value, count]) => {
        const copy = labels ? labels[value] || { label: value, description: value } : null;
        const checkbox = (
          <Checkbox
            key={value}
            label={
              <Group gap="xs" justify="space-between" w="100%" wrap={copy ? 'nowrap' : undefined}>
                {marker?.(value)}
                <Text size="xs" style={{ flex: 1 }}>{copy ? copy.label : value}</Text>
                <Text size="xs" c="dimmed">{formatCount(count)}</Text>
              </Group>
            }
            checked={selected.includes(value)}
            disabled={disabled}
            onChange={(event) => onToggle(value, event.currentTarget.checked)}
            size="xs"
            color={color?.(value)}
            styles={{ label: { width: '100%' } }}
          />
        );
        // Checkbox would hand the tooltip to its box alone: the whole row
        // opens it, and it opens beside the row instead of over the label.
        return copy ? (
          <Tooltip key={value} label={copy.description} position="right" withArrow>
            <Box>{checkbox}</Box>
          </Tooltip>
        ) : checkbox;
      })}
    </Stack>
  );
}

const TAG_ORIGIN_LABELS: Record<TagOrigin, string> = {
  human: 'Tagged by a human',
  agent: 'Tagged by AI',
  both: 'Tagged by a human and by AI',
};

// The origins the tag list can be narrowed to, named as in Show Only.
const TAG_ORIGIN_CHOICES = [
  { label: 'All', value: 'all' },
  { label: 'Human', value: 'human' },
  { label: 'AI', value: 'agent' },
];

// How tall the tag list grows before it scrolls, about a dozen tags, so that
// the sections below it stay in reach.
const TAG_LIST_MAX_HEIGHT = 264;

// The tag search ignores case, blanks, hyphens and underscores, so that it
// finds every spelling of a tag: "cobalt strike" finds cobalt-strike and
// cobaltstrike.
function squashTag(text: string) {
  return text.toLowerCase().replace(/[\s_-]+/g, '');
}

// One saved exclusion: its pattern, who saved it, and its remove button. An
// agent's has a blue edge and the robot, as AI annotations do.
function ExclusionRow({ filter, onRemove }: { filter: ExclusionFilter; onRemove: (id: number) => void }) {
  const origin = exclusionOrigin(filter);
  return (
    <Group
      component="li"
      gap="xs"
      justify="space-between"
      wrap="nowrap"
      p={4}
      style={{
        background: 'var(--mantine-color-dark-6)',
        borderRadius: 'var(--mantine-radius-xs)',
        borderLeft: `2px solid ${origin.agent ? 'var(--mantine-color-forensicBlue-5)' : 'transparent'}`,
      }}
    >
      <Box style={{ flex: 1, minWidth: 0 }}>
        <Group gap={4} wrap="nowrap">
          {origin.agent && (
            <Box component="span" role="img" aria-label="Saved by an agent" style={{ display: 'inline-flex', flexShrink: 0 }}>
              <IconRobot size={12} color="var(--mantine-color-forensicBlue-4)" />
            </Box>
          )}
          <Text size="xs" ff="monospace" style={{ flex: 1 }} title={filter.pattern}>
            {truncateMiddle(filter.pattern, 35)}
          </Text>
        </Group>
        <Text size="xs" c={origin.agent ? 'forensicBlue.3' : 'dimmed'} style={{ overflowWrap: 'anywhere' }}>
          {origin.label}
        </Text>
      </Box>
      <Tooltip label="Remove">
        <ActionIcon
          variant="subtle"
          color="red"
          size="xs"
          onClick={() => onRemove(filter.id)}
          aria-label={`Remove exclusion ${filter.pattern}`}
        >
          <IconTrash size={12} />
        </ActionIcon>
      </Tooltip>
    </Group>
  );
}

// The person icon for a human, the robot for AI, as in Show Only.
function TagOriginMarker({ origin }: { origin: TagOrigin }) {
  const label = TAG_ORIGIN_LABELS[origin];
  return (
    <Box component="span" role="img" aria-label={label} title={label} style={{ display: 'inline-flex', gap: 2, flexShrink: 0 }}>
      {origin !== 'agent' && <IconUser size={12} color="var(--mantine-color-forensicGreen-4)" />}
      {origin !== 'human' && <IconRobot size={12} color="var(--mantine-color-forensicBlue-4)" />}
    </Box>
  );
}

// The Tags section: the case's tags with their counts and origins, in the
// server's order. A search and, when the tags come from more than one origin,
// an origin choice narrow the list; neither filters the evidence, and the
// selected tags stay listed. The section remembers per viewer whether it is
// open, and the list scrolls once it is taller than TAG_LIST_MAX_HEIGHT.
// Merge tags… opens the merge dialog with the search typed here.
function TagsSection({
  tagCounts,
  tagOrigins = {},
  selected,
  logic,
  onSelectedChange,
  onLogicChange,
  onMergeTags,
}: {
  tagCounts: Record<string, number>;
  tagOrigins?: Record<string, TagOrigin>;
  selected: string[];
  logic: 'or' | 'and';
  onSelectedChange: (selected: string[]) => void;
  onLogicChange: (logic: 'or' | 'and') => void;
  onMergeTags?: (sources: string[], target: string) => Promise<void>;
}) {
  const [merging, setMerging] = useState(false);
  const [expanded, setExpanded] = useLocalStorage({
    key: 'thor-lens:filters-tags-expanded:v1',
    defaultValue: true,
    getInitialValueInEffect: false,
  });
  const [search, setSearch] = useState('');
  const [origin, setOrigin] = useState<'all' | AnnotationCategory>('all');

  const counted = new Set(Object.keys(tagCounts));
  const tags = [...counted, ...selected.filter((tag) => !counted.has(tag))];
  // A tag named like an Object property, such as constructor, has no origin
  // unless the server sent one.
  const originOf = (tag: string) => (Object.prototype.hasOwnProperty.call(tagOrigins, tag) ? tagOrigins[tag] : undefined);
  const offersOrigin = new Set(tags.flatMap((tag) => originOf(tag) ?? [])).size > 1;
  const shownOrigin = offersOrigin ? origin : 'all';
  const query = squashTag(search);
  const listed = tags.filter((tag) => selected.includes(tag) || (
    (shownOrigin === 'all' || originOf(tag) === shownOrigin || originOf(tag) === 'both')
    && squashTag(tag).includes(query)
  ));
  const narrowed = query !== '' || shownOrigin !== 'all';

  return (
    <FacetSection
      title="Tags"
      expanded={expanded}
      onToggle={() => setExpanded(!expanded)}
      count={selected.length}
      onClear={() => onSelectedChange([])}
    >
      <TextInput
        placeholder="Search tags"
        aria-label="Search tags"
        size="xs"
        mb="xs"
        leftSection={<IconSearch size={12} />}
        rightSection={search ? (
          <CloseButton size="xs" onClick={() => setSearch('')} aria-label="Clear tag search" />
        ) : null}
        value={search}
        onChange={(event) => setSearch(event.currentTarget.value)}
      />
      <Group gap="xs" justify="space-between" mb="xs">
        <SegmentedControl
          value={logic}
          onChange={(value) => onLogicChange(value as 'or' | 'and')}
          data={[
            { label: 'OR', value: 'or' },
            { label: 'AND', value: 'and' },
          ]}
          size="xs"
        />
        {offersOrigin ? (
          <SegmentedControl
            aria-label="Tag origin"
            value={shownOrigin}
            onChange={(value) => setOrigin(value as 'all' | AnnotationCategory)}
            data={TAG_ORIGIN_CHOICES}
            size="xs"
          />
        ) : null}
      </Group>
      {/* Not ScrollArea.Autosize: its flex wrapper grows to the longest tag. */}
      <ScrollArea type="auto" scrollbars="y" offsetScrollbars="present" scrollbarSize={6} styles={{ viewport: { maxHeight: TAG_LIST_MAX_HEIGHT } }}>
        {/* Tags show their counts without digit grouping. */}
        <FacetCheckboxList
          entries={listed.map((tag) => [tag, counted.has(tag) ? tagCounts[tag] : 0] as const)}
          selected={selected}
          formatCount={String}
          marker={(tag) => {
            const tagOrigin = originOf(tag);
            return tagOrigin ? <TagOriginMarker origin={tagOrigin} /> : null;
          }}
          onToggle={(tag, checked) => onSelectedChange(toggleValue(selected, tag, checked))}
        />
      </ScrollArea>
      {listed.length === 0 && search ? (
        <Text size="xs" c="dimmed">No tag matches “{search}”.</Text>
      ) : narrowed ? (
        <Text size="xs" c="dimmed" mt={4}>{listed.length} of {tags.length} tags</Text>
      ) : null}
      {onMergeTags ? (
        <>
          <Button variant="subtle" size="compact-xs" mt={4} leftSection={<IconArrowMerge size={12} />} onClick={() => setMerging(true)}>
            Merge tags…
          </Button>
          <TagMergeDialog opened={merging} initialSearch={search} onClose={() => setMerging(false)} onMerge={onMergeTags} />
        </>
      ) : null}
    </FacetSection>
  );
}

// How long the search box waits after the last keystroke before it applies
// the typed text.
const SEARCH_DEBOUNCE_MS = 300;

// The search box keeps the typed text to itself and applies it after a pause,
// on Enter and when it loses the focus, so a keystroke re-renders only this
// box: not the facet sections and not the rest of the Timeline.
function SearchBox({
  search,
  inputRef,
  autoFocus,
  onSearchChange,
  onSearch,
}: {
  search: string;
  inputRef: React.RefObject<HTMLInputElement>;
  autoFocus: boolean;
  onSearchChange: (search: string) => void;
  onSearch: () => void;
}) {
  const [draft, setDraft] = useState(search);
  // The text this box applied, until it comes back as the search.
  const appliedRef = useRef<string | null>(null);

  // A search set elsewhere (a reset, a pivot) replaces the typed text. The
  // text this box applied coming back keeps what was typed since.
  useEffect(() => {
    const ownText = search === appliedRef.current;
    appliedRef.current = null;
    if (!ownText) setDraft(search);
  }, [search]);

  const apply = useCallback((text: string) => {
    if (text === search || text === appliedRef.current) return;
    appliedRef.current = text;
    onSearchChange(text);
  }, [search, onSearchChange]);

  useEffect(() => {
    if (draft === search) return undefined;
    const timer = window.setTimeout(() => apply(draft), SEARCH_DEBOUNCE_MS);
    return () => window.clearTimeout(timer);
  }, [draft, search, apply]);

  return (
    <TextInput
      ref={inputRef}
      data-autofocus={autoFocus || undefined}
      placeholder="Search evidence… (/)"
      aria-label="Search evidence"
      size="xs"
      leftSection={<IconSearch size={14} />}
      rightSection={
        draft ? (
          <CloseButton
            size="xs"
            onClick={() => {
              setDraft('');
              apply('');
            }}
            aria-label="Clear search"
          />
        ) : null
      }
      value={draft}
      onChange={(e) => setDraft(e.target.value)}
      onKeyDown={(e) => {
        if (e.key !== 'Enter') return;
        if (draft !== search) apply(draft);
        else onSearch();
      }}
      onBlur={() => apply(draft)}
      style={{ flex: 1 }}
    />
  );
}

export function FiltersPanel({
  filters,
  objectTypeCounts,
  objectTypeCountsLoading,
  facetCountsLoading,
  facetCountsError,
  timeKindCounts,
  timeBasisCounts,
  recordKindCounts,
  assessmentRoleAvailable,
  tagCounts,
  tagOrigins,
  hostnames,
  hostnameCounts,
  scanStateCounts,
  comparedHostnames,
  exclusionFilters,
  exclusionsRevealRequest = 0,
  searchInputRef,
  autoFocusSearch = false,
  onFiltersChange,
  onSearchChange,
  onSearch,
  onRefresh,
  onRetryFacetCounts,
  refreshing,
  onRemoveExclusionFilter,
  onMergeTags,
}: FiltersPanelProps) {
  const [exclusionsExpanded, setExclusionsExpanded] = useState(false);
  const [typesExpanded, setTypesExpanded] = useState(false);
  const [timeKindsExpanded, setTimeKindsExpanded] = useState(false);
  const [semanticsExpanded, setSemanticsExpanded] = useState(false);
  const [hostnamesExpanded, setHostnamesExpanded] = useState(true);
  const [scanStatesExpanded, setScanStatesExpanded] = useState(true);
  const [minScoreDraft, setMinScoreDraft] = useState(filters.minScore);
  const facetCountsUpdating = facetCountsLoading && !facetCountsError;
  const refreshIndicatorActive = refreshing || facetCountsUpdating;

  useEffect(() => {
    setMinScoreDraft(filters.minScore);
  }, [filters.minScore]);

  const exclusionsSectionRef = useRef<HTMLDivElement>(null);
  // A revealed section comes into view again once it has opened: before, its
  // saved patterns take no room.
  const exclusionsRevealPending = useRef(false);
  useEffect(() => {
    if (!exclusionsRevealRequest) return;
    exclusionsRevealPending.current = true;
    setExclusionsExpanded(true);
    exclusionsSectionRef.current?.querySelector('button')?.focus({ preventScroll: true });
    exclusionsSectionRef.current?.scrollIntoView({ block: 'nearest' });
  }, [exclusionsRevealRequest]);

  const handleRecordKindChange = (kind: string, checked: boolean) => {
    const newKinds = toggleValue(filters.selectedRecordKinds, kind, checked);
    const remainsDetectionScope = newKinds.length === 1 && newKinds[0] === 'assessment';
    onFiltersChange({
      ...filters,
      selectedRecordKinds: newKinds,
      detectionBearing: filters.detectionBearing && remainsDetectionScope,
    });
  };

  const hostnameEntries = [...new Set([...hostnames, ...Object.keys(hostnameCounts)])]
    .filter((hostname) => hostname && hostname !== '(unknown)')
    .map((hostname) => [hostname, hostnameCounts[hostname] || 0] as const)
    .sort((left, right) => right[1] - left[1] || left[0].localeCompare(right[0]));
  const objectTypeEntries = facetEntries(objectTypeCounts, filters.selectedTypes);
  // One entry per time kind, its spellings counted and selected together.
  const selectedTimeKinds = [...new Set(filters.selectedTimeKinds.map(canonicalTimeKind))];
  const timeKindEntries = facetEntries(mergeTimeKindCounts(timeKindCounts), selectedTimeKinds);
  const timeKindLabels = Object.fromEntries(timeKindEntries.map(([kind]) => [kind, {
    label: timeKindLabel(kind),
    description: `Stored as ${timeKindRawValues(kind).join(' or ')}`,
  }]));
  const timeBasisEntries = facetEntries(timeBasisCounts, filters.selectedTimeBases);
  const recordKindEntries = facetEntries(recordKindCounts, filters.selectedRecordKinds);
  const timelineMeaningAvailable = assessmentRoleAvailable
    || hasMeaningfulFacetValue(timeBasisCounts, 'none')
    || hasMeaningfulFacetValue(recordKindCounts);
  const timelineMeaningSelections = filters.selectedRecordKinds.length
    + filters.selectedTimeBases.length
    + (filters.detectionBearing ? 1 : 0);
  const scanStateEntries = facetEntries(scanStateCounts, filters.selectedScanStates)
    .filter(([state]) => ['receiving', 'complete', 'partial', 'unknown'].includes(state)) as Array<readonly [ScanState, number]>;

  const handleAnnotationFilterChange = (
    field: 'bookmarkedBy' | 'taggedBy' | 'commentedBy',
    category: AnnotationCategory,
    checked: boolean
  ) => {
    onFiltersChange({ ...filters, [field]: toggleValue(filters[field], category, checked) });
  };

  return (
    <Box
      p="xs"
      style={{
        background: 'var(--mantine-color-dark-7)',
        display: 'flex',
        flexDirection: 'column',
        height: '100%',
        width: '100%',
      }}
    >
      <Group gap="xs" mb="sm" align="flex-start" wrap="nowrap">
        <SearchBox
          search={filters.search}
          inputRef={searchInputRef}
          autoFocus={autoFocusSearch}
          onSearchChange={onSearchChange}
          onSearch={onSearch}
        />
        <Tooltip label={refreshIndicatorActive ? 'Updating evidence and filter counts' : 'Refresh evidence and annotations'}>
          <ActionIcon
            variant="light"
            color="forensicBlue"
            size="input-xs"
            onClick={onRefresh}
            disabled={refreshing}
            aria-label={refreshIndicatorActive ? 'Updating evidence and filter counts' : 'Refresh evidence and annotations'}
            aria-busy={refreshIndicatorActive}
          >
            <IconRefresh size={14} className={refreshIndicatorActive ? 'spin' : undefined} />
          </ActionIcon>
        </Tooltip>
      </Group>

      <VisuallyHidden role="status" aria-live="polite">
        {facetCountsUpdating ? 'Updating filter counts.' : ''}
      </VisuallyHidden>

      {facetCountsError ? (
        <Alert
          color="forensicYellow"
          variant="light"
          icon={<IconAlertTriangle size={15} />}
          title="Filter counts unavailable"
          role="alert"
          mb="sm"
          py={6}
        >
          <Stack gap={6}>
            <Text size="xs" c="dimmed" lineClamp={2}>
              {facetCountsError}
            </Text>
            <Button
              size="compact-xs"
              variant="light"
              color="forensicYellow"
              onClick={onRetryFacetCounts}
              loading={facetCountsLoading}
              style={{ alignSelf: 'flex-start' }}
            >
              Retry counts
            </Button>
          </Stack>
        </Alert>
      ) : null}

      <ScrollArea style={{ flex: 1 }} scrollbarSize={6}>
        <Stack gap="md">
          {/* Object Types - Collapsed by default */}
          <FacetSection
            title="Object Types"
            expanded={typesExpanded}
            onToggle={() => setTypesExpanded(!typesExpanded)}
            count={filters.selectedTypes.length}
            onClear={() => onFiltersChange({ ...filters, selectedTypes: [] })}
          >
            <IncludeExcludeToggle
              label="Filter"
              value={filters.objectTypeMode}
              onChange={(objectTypeMode) => onFiltersChange({ ...filters, objectTypeMode })}
            />
            {objectTypeCountsLoading && objectTypeEntries.length === 0 ? (
              <Group justify="center" py="sm">
                <Loader size="xs" color="forensicBlue" aria-label="Loading object type counts" />
              </Group>
            ) : (
              <FacetCheckboxList
                entries={objectTypeEntries}
                selected={filters.selectedTypes}
                onToggle={(type, checked) => onFiltersChange({
                  ...filters,
                  selectedTypes: toggleValue(filters.selectedTypes, type, checked),
                })}
              />
            )}
          </FacetSection>

          {timelineMeaningAvailable ? (
            <FacetSection
              title="Timeline meaning"
              expanded={semanticsExpanded}
              onToggle={() => setSemanticsExpanded(!semanticsExpanded)}
              count={timelineMeaningSelections}
            >
              <Stack gap="sm">
                {recordKindEntries.length > 0 && (
                  <Box>
                    <Text size="xs" c="dimmed" fw={600} mb={4}>
                      Record role
                    </Text>
                    <FacetCheckboxList
                      entries={recordKindEntries}
                      selected={filters.selectedRecordKinds}
                      labels={RECORD_KIND_LABELS}
                      disabled={filters.detectionBearing}
                      onToggle={handleRecordKindChange}
                    />
                    {assessmentRoleAvailable ? <Checkbox
                      mt="xs"
                      label={
                        <Box>
                          <Text size="xs">Detection-bearing only</Text>
                          <Text size="xs" c="dimmed">Assessments with THOR detection reasons</Text>
                        </Box>
                      }
                      checked={filters.detectionBearing}
                      onChange={(event) => onFiltersChange({
                        ...filters,
                        detectionBearing: event.currentTarget.checked,
                        ...(event.currentTarget.checked ? { selectedRecordKinds: ['assessment'] } : {}),
                      })}
                      size="xs"
                    /> : null}
                  </Box>
                )}

                {timeBasisEntries.length > 0 && (
                  <Box>
                    <IncludeExcludeToggle
                      label="Timestamp basis"
                      mb={4}
                      value={filters.timeBasisMode}
                      onChange={(timeBasisMode) => onFiltersChange({ ...filters, timeBasisMode })}
                    />
                    <FacetCheckboxList
                      entries={timeBasisEntries}
                      selected={filters.selectedTimeBases}
                      labels={TIME_BASIS_LABELS}
                      onToggle={(basis, checked) => onFiltersChange({
                        ...filters,
                        selectedTimeBases: toggleValue(filters.selectedTimeBases, basis, checked),
                      })}
                    />
                  </Box>
                )}

                {timelineMeaningSelections > 0 && (
                  <Button
                    variant="subtle"
                    size="xs"
                    color="gray"
                    onClick={() => onFiltersChange({
                      ...filters,
                      selectedRecordKinds: [],
                      selectedTimeBases: [],
                      detectionBearing: false,
                    })}
                  >
                    Clear
                  </Button>
                )}
              </Stack>
            </FacetSection>
          ) : null}

          {/* Time Kinds - Collapsible (collapsed by default) */}
          {timeKindEntries.length > 0 && (
            <FacetSection
              title="Time Kind"
              expanded={timeKindsExpanded}
              onToggle={() => setTimeKindsExpanded(!timeKindsExpanded)}
              count={selectedTimeKinds.length}
              onClear={() => onFiltersChange({ ...filters, selectedTimeKinds: [] })}
            >
              <IncludeExcludeToggle
                label="Filter"
                value={filters.timeKindMode}
                onChange={(timeKindMode) => onFiltersChange({ ...filters, timeKindMode })}
              />
              <FacetCheckboxList
                entries={timeKindEntries}
                selected={selectedTimeKinds}
                labels={timeKindLabels}
                onToggle={(kind, checked) => onFiltersChange({
                  ...filters,
                  selectedTimeKinds: toggleValue(selectedTimeKinds, kind, checked),
                })}
              />
              {timeKindEntries.some(([kind]) => NO_TIMELINE_TIME_KINDS.includes(kind)) ? (
                <Text size="xs" c="dimmed" mt={4}>
                  Untimed rows have no usable timestamp; an out-of-range timestamp cannot be stored.
                  Neither has a timeline time.
                </Text>
              ) : null}
            </FacetSection>
          )}

          {scanStateEntries.length > 0 && (
            <FacetSection
              title="Source scan status"
              expanded={scanStatesExpanded}
              onToggle={() => setScanStatesExpanded(!scanStatesExpanded)}
              count={filters.selectedScanStates.length}
              onClear={() => onFiltersChange({ ...filters, selectedScanStates: [] })}
            >
              <FacetCheckboxList
                entries={scanStateEntries}
                selected={filters.selectedScanStates}
                labels={SCAN_STATE_LABELS}
                color={(state) => state === 'receiving' ? 'cyan' : state === 'partial' ? 'orange' : 'forensicBlue'}
                onToggle={(state, checked) => onFiltersChange({
                  ...filters,
                  selectedScanStates: toggleValue(filters.selectedScanStates, state, checked),
                })}
              />
            </FacetSection>
          )}

          {/* Hostnames - only shown for multi-host cases */}
          {hostnameEntries.length > 1 && (
            <FacetSection
              title="Hosts"
              expanded={hostnamesExpanded}
              onToggle={() => setHostnamesExpanded(!hostnamesExpanded)}
              count={filters.selectedHostnames.length}
              onClear={() => onFiltersChange({ ...filters, selectedHostnames: [] })}
            >
              <Stack gap={4}>
                {hostnameEntries.map(([hostname, count]) => (
                  <Checkbox
                    key={hostname}
                    label={
                      <Group gap="xs" justify="space-between" w="100%" wrap="nowrap">
                        <Group gap={6} wrap="nowrap" style={{ flex: 1, minWidth: 0 }}>
                          <Box
                            aria-hidden="true"
                            style={{ width: 8, height: 8, borderRadius: 2, background: getComparisonHostnameColor(hostname, comparedHostnames), flexShrink: 0 }}
                          />
                          <Text size="xs" ff="monospace" style={{ flex: 1, overflow: 'hidden', textOverflow: 'ellipsis' }}>
                            {hostname}
                          </Text>
                        </Group>
                        <Tooltip label="Expanded evidence rows matching all other active filters" withArrow>
                          <Text size="xs" c="dimmed">{count.toLocaleString()}</Text>
                        </Tooltip>
                      </Group>
                    }
                    checked={filters.selectedHostnames.includes(hostname)}
                    onChange={(e) => onFiltersChange({
                      ...filters,
                      selectedHostnames: toggleValue(filters.selectedHostnames, hostname, e.currentTarget.checked),
                    })}
                    size="xs"
                    styles={{ label: { width: '100%' } }}
                  />
                ))}
              </Stack>
            </FacetSection>
          )}

          {/* Minimum Score */}
          <Box>
            <Group gap="xs" mb="xs">
              <IconFlame size={14} style={{ color: 'var(--mantine-color-forensicYellow-4)' }} />
              <Text size="xs" fw={600} c="dimmed" tt="uppercase">
                Min Score
              </Text>
              {filters.minScore > 0 && (
                <Text size="xs" c={scoreBandColor(getThorScoreBand(filters.minScore), 'token')} fw={600}>
                  {formatMinScore(filters.minScore)}
                </Text>
              )}
            </Group>
            <Box px={10} mb="xs">
              {/* Step 1 and a mark at each band start, so the slider reaches
                  every shortcut; any other minimum works the same. */}
              <Slider
                value={minScoreDraft}
                onChange={setMinScoreDraft}
                onChangeEnd={(value) => onFiltersChange({ ...filters, minScore: value })}
                min={0}
                max={100}
                step={1}
                marks={[
                  ...MIN_SCORE_SHORTCUTS.map(({ value }) => ({ value, label: String(value) })),
                  { value: 100, label: '100' },
                ]}
                size="xs"
                color={scoreBandColor(getThorScoreBand(minScoreDraft), 'token')}
                thumbLabel="Minimum score"
                styles={{
                  markLabel: {
                    fontSize: 9,
                    whiteSpace: 'nowrap',
                  },
                }}
              />
            </Box>
            <Group gap={4} wrap="nowrap">
              {MIN_SCORE_SHORTCUTS.map(({ value, band, description }) => (
                <Button
                  key={value}
                  size="xs"
                  variant={filters.minScore === value ? 'filled' : 'subtle'}
                  color={band === 'unscored' ? 'gray' : scoreBandColor(band, 'token')}
                  aria-label={description}
                  aria-pressed={filters.minScore === value}
                  title={description}
                  onClick={() => {
                    setMinScoreDraft(value);
                    onFiltersChange({ ...filters, minScore: value });
                  }}
                  px={6}
                >
                  {value}+
                </Button>
              ))}
            </Group>
          </Box>

          {/* Show Only */}
          <Box>
            <Text size="xs" fw={600} c="dimmed" tt="uppercase" mb="xs">
              Show Only
            </Text>
            <Stack gap="sm">
              {ANNOTATION_ORIGIN_GROUPS.map(({ category, label, color, icon: OriginIcon }) => (
                <Box
                  key={category}
                  pl="xs"
                  style={{ borderLeft: `2px solid var(--mantine-color-${color}-6)` }}
                >
                  <Group gap={6} mb={4}>
                    <OriginIcon size={13} color={`var(--mantine-color-${color}-4)`} />
                    <Text size="xs" fw={600} c={`${color}.4`}>{label}</Text>
                  </Group>
                  <Stack gap={4}>
                    <Checkbox
                      label={<Group gap={6}><IconBookmark size={13} /><Text size="xs">Bookmarked</Text></Group>}
                      aria-label={`Bookmarked (${label})`}
                      checked={filters.bookmarkedBy.includes(category)}
                      onChange={(e) => handleAnnotationFilterChange('bookmarkedBy', category, e.currentTarget.checked)}
                      color={color}
                      size="xs"
                    />
                    <Checkbox
                      label={<Group gap={6}><IconTag size={13} /><Text size="xs">Tagged</Text></Group>}
                      aria-label={`Tagged (${label})`}
                      checked={filters.taggedBy.includes(category)}
                      onChange={(e) => handleAnnotationFilterChange('taggedBy', category, e.currentTarget.checked)}
                      color={color}
                      size="xs"
                    />
                    <Checkbox
                      label={<Group gap={6}><IconMessageCircle size={13} /><Text size="xs">Commented</Text></Group>}
                      aria-label={`Commented (${label})`}
                      checked={filters.commentedBy.includes(category)}
                      onChange={(e) => handleAnnotationFilterChange('commentedBy', category, e.currentTarget.checked)}
                      color={color}
                      size="xs"
                    />
                  </Stack>
                </Box>
              ))}
            </Stack>
          </Box>

          {Object.keys(tagCounts).length > 0 && (
            <TagsSection
              tagCounts={tagCounts}
              tagOrigins={tagOrigins}
              selected={filters.selectedTags}
              logic={filters.tagLogic}
              onSelectedChange={(selectedTags) => onFiltersChange({ ...filters, selectedTags })}
              onLogicChange={(tagLogic) => onFiltersChange({ ...filters, tagLogic })}
              onMergeTags={onMergeTags}
            />
          )}

          {/* Exclusion Filters - Collapsed by default */}
          {exclusionFilters.length > 0 && (
            <FacetSection
              sectionRef={exclusionsSectionRef}
              onOpened={() => {
                if (!exclusionsRevealPending.current) return;
                exclusionsRevealPending.current = false;
                exclusionsSectionRef.current?.scrollIntoView({ block: 'nearest' });
              }}
              title="Exclusions"
              icon={<IconFilter size={14} style={{ color: 'var(--mantine-color-forensicYellow-4)' }} />}
              expanded={exclusionsExpanded}
              onToggle={() => setExclusionsExpanded(!exclusionsExpanded)}
              count={exclusionFilters.length}
              countColor="forensicYellow"
            >
              <Stack gap={4} component="ul" m={0} p={0} style={{ listStyle: 'none' }}>
                {exclusionFilters.map((filter) => (
                  <ExclusionRow key={filter.id} filter={filter} onRemove={onRemoveExclusionFilter} />
                ))}
              </Stack>
            </FacetSection>
          )}
        </Stack>
      </ScrollArea>
    </Box>
  );
}
