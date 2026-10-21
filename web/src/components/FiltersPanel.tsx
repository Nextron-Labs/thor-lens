import { useEffect, useState } from 'react';
import { Alert, Box, TextInput, Text, Checkbox, Stack, Group, Button, SegmentedControl, ScrollArea, Slider, Collapse, Badge, ActionIcon, Tooltip, CloseButton, Loader, UnstyledButton, VisuallyHidden } from '@mantine/core';
import { IconAlertTriangle, IconSearch, IconFlame, IconFilter, IconChevronDown, IconChevronRight, IconTrash, IconBookmark, IconTag, IconRefresh, IconMessageCircle, IconRobot, IconUser } from '@tabler/icons-react';
import type { Filters } from '../hooks/useAppState';
import type { AnnotationCategory, ExclusionFilter, ScanState } from '../api/types';
import { getComparisonHostnameColor } from '../theme';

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
  hostnames: string[];
  hostnameCounts: Record<string, number>;
  scanStateCounts: Record<string, number>;
  comparedHostnames: string[];
  exclusionFilters: ExclusionFilter[];
  searchInputRef: React.RefObject<HTMLInputElement>;
  onFiltersChange: (filters: Filters) => void;
  onSearch: () => void;
  onRefresh: () => void;
  onRetryFacetCounts: () => void;
  refreshing: boolean;
  onRemoveExclusionFilter: (id: number) => void;
}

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

const NON_MEANINGFUL_FACET_VALUES = new Set([
  '',
  '(empty)',
  '(unknown)',
  'legacy',
  'unknown',
]);

function hasMeaningfulFacetEntry(
  entries: Array<readonly [string, number]>,
  additionallyIgnoredValue?: string,
): boolean {
  return entries.some(([value, count]) => {
    const normalizedValue = value.trim().toLowerCase();
    return count > 0
      && !NON_MEANINGFUL_FACET_VALUES.has(normalizedValue)
      && normalizedValue !== additionallyIgnoredValue;
  });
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
  hostnames,
  hostnameCounts,
  scanStateCounts,
  comparedHostnames,
  exclusionFilters,
  searchInputRef,
  onFiltersChange,
  onSearch,
  onRefresh,
  onRetryFacetCounts,
  refreshing,
  onRemoveExclusionFilter,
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

  const handleTypeChange = (type: string, checked: boolean) => {
    const newTypes = checked
      ? [...filters.selectedTypes, type]
      : filters.selectedTypes.filter(t => t !== type);
    onFiltersChange({ ...filters, selectedTypes: newTypes });
  };

  const handleTimeKindChange = (kind: string, checked: boolean) => {
    const newKinds = checked
      ? [...filters.selectedTimeKinds, kind]
      : filters.selectedTimeKinds.filter(k => k !== kind);
    onFiltersChange({ ...filters, selectedTimeKinds: newKinds });
  };

  const handleTimeBasisChange = (basis: string, checked: boolean) => {
    const newBases = checked
      ? [...filters.selectedTimeBases, basis]
      : filters.selectedTimeBases.filter(value => value !== basis);
    onFiltersChange({ ...filters, selectedTimeBases: newBases });
  };

  const handleRecordKindChange = (kind: string, checked: boolean) => {
    const newKinds = checked
      ? [...filters.selectedRecordKinds, kind]
      : filters.selectedRecordKinds.filter(value => value !== kind);
    const remainsDetectionScope = newKinds.length === 1 && newKinds[0] === 'assessment';
    onFiltersChange({
      ...filters,
      selectedRecordKinds: newKinds,
      detectionBearing: filters.detectionBearing && remainsDetectionScope,
    });
  };

  const handleHostnameChange = (hostname: string, checked: boolean) => {
    const newHostnames = checked
      ? [...filters.selectedHostnames, hostname]
      : filters.selectedHostnames.filter(h => h !== hostname);
    onFiltersChange({ ...filters, selectedHostnames: newHostnames });
  };

  const handleScanStateChange = (scanState: ScanState, checked: boolean) => {
    const selectedScanStates = checked
      ? [...filters.selectedScanStates, scanState]
      : filters.selectedScanStates.filter((value) => value !== scanState);
    onFiltersChange({ ...filters, selectedScanStates });
  };

  const handleTagChange = (tag: string, checked: boolean) => {
    const newTags = checked
      ? [...filters.selectedTags, tag]
      : filters.selectedTags.filter(t => t !== tag);
    onFiltersChange({ ...filters, selectedTags: newTags });
  };

  const hostnameEntries = [...new Set([...hostnames, ...Object.keys(hostnameCounts)])]
    .filter((hostname) => hostname && hostname !== '(unknown)')
    .map((hostname) => [hostname, hostnameCounts[hostname] || 0] as const)
    .sort((left, right) => right[1] - left[1] || left[0].localeCompare(right[0]));
  const objectTypeEntries = facetEntries(objectTypeCounts, filters.selectedTypes);
  const timeKindEntries = facetEntries(timeKindCounts, filters.selectedTimeKinds);
  const timeBasisEntries = facetEntries(timeBasisCounts, filters.selectedTimeBases);
  const recordKindEntries = facetEntries(recordKindCounts, filters.selectedRecordKinds);
  const timelineMeaningAvailable = assessmentRoleAvailable
    || hasMeaningfulFacetEntry(timeBasisEntries, 'none')
    || hasMeaningfulFacetEntry(recordKindEntries);
  const scanStateEntries = facetEntries(scanStateCounts, filters.selectedScanStates)
    .filter(([state]) => ['receiving', 'complete', 'partial', 'unknown'].includes(state)) as Array<readonly [ScanState, number]>;

  const handleAnnotationFilterChange = (
    field: 'bookmarkedBy' | 'taggedBy' | 'commentedBy',
    category: AnnotationCategory,
    checked: boolean
  ) => {
    const categories = checked
      ? [...filters[field], category]
      : filters[field].filter((value) => value !== category);
    onFiltersChange({ ...filters, [field]: categories });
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
        <TextInput
          ref={searchInputRef}
          placeholder="Search evidence… (/)"
          aria-label="Search evidence"
          size="xs"
          leftSection={<IconSearch size={14} />}
          rightSection={
            filters.search ? (
              <CloseButton
                size="xs"
                onClick={() => {
                  onFiltersChange({ ...filters, search: '' });
                }}
                aria-label="Clear search"
              />
            ) : null
          }
          value={filters.search}
          onChange={(e) => onFiltersChange({ ...filters, search: e.target.value })}
          onKeyDown={(e) => e.key === 'Enter' && onSearch()}
          style={{ flex: 1 }}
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
          <Box>
            <UnstyledButton
              w="100%"
              mb="xs"
              onClick={() => setTypesExpanded(!typesExpanded)}
              aria-expanded={typesExpanded}
            >
              <Group gap="xs">
                {typesExpanded ? (
                  <IconChevronDown size={14} style={{ color: 'var(--mantine-color-dimmed)' }} />
                ) : (
                  <IconChevronRight size={14} style={{ color: 'var(--mantine-color-dimmed)' }} />
                )}
                <Text size="xs" fw={600} c="dimmed" tt="uppercase">
                  Object Types
                </Text>
                {filters.selectedTypes.length > 0 && (
                  <Badge size="xs" variant="filled" color="forensicBlue">
                    {filters.selectedTypes.length}
                  </Badge>
                )}
              </Group>
            </UnstyledButton>
            <Collapse in={typesExpanded}>
              <Group justify="space-between" align="center" mb="xs">
                <Text size="xs" c="dimmed" fw={600}>
                  Filter
                </Text>
                <SegmentedControl
                  value={filters.objectTypeMode}
                  onChange={(value) => onFiltersChange({ ...filters, objectTypeMode: value as 'include' | 'exclude' })}
                  data={[
                    { label: 'Include', value: 'include' },
                    { label: 'Exclude', value: 'exclude' },
                  ]}
                  size="xs"
                  color="forensicBlue"
                />
              </Group>
              {objectTypeCountsLoading && objectTypeEntries.length === 0 ? (
                <Group justify="center" py="sm">
                  <Loader size="xs" color="forensicBlue" aria-label="Loading object type counts" />
                </Group>
              ) : (
                <Stack gap={4}>
                  {objectTypeEntries.map(([type, count]) => (
                    <Checkbox
                      key={type}
                      label={
                        <Group gap="xs" justify="space-between" w="100%">
                          <Text size="xs" style={{ flex: 1 }}>{type}</Text>
                          <Text size="xs" c="dimmed">{count.toLocaleString()}</Text>
                        </Group>
                      }
                      checked={filters.selectedTypes.includes(type)}
                      onChange={(e) => handleTypeChange(type, e.currentTarget.checked)}
                      size="xs"
                      styles={{ label: { width: '100%' } }}
                    />
                  ))}
                </Stack>
              )}
              {filters.selectedTypes.length > 0 && (
                <Button
                  variant="subtle"
                  size="xs"
                  color="gray"
                  mt="xs"
                  onClick={() => onFiltersChange({ ...filters, selectedTypes: [] })}
                >
                  Clear
                </Button>
              )}
            </Collapse>
          </Box>

          {timelineMeaningAvailable ? (
            <Box>
              <UnstyledButton
                w="100%"
                mb="xs"
                onClick={() => setSemanticsExpanded(!semanticsExpanded)}
                aria-expanded={semanticsExpanded}
              >
                <Group gap="xs">
                  {semanticsExpanded ? (
                    <IconChevronDown size={14} style={{ color: 'var(--mantine-color-dimmed)' }} />
                  ) : (
                    <IconChevronRight size={14} style={{ color: 'var(--mantine-color-dimmed)' }} />
                  )}
                  <Text size="xs" fw={600} c="dimmed" tt="uppercase">
                    Timeline meaning
                  </Text>
                  {(filters.selectedRecordKinds.length + filters.selectedTimeBases.length + (filters.detectionBearing ? 1 : 0)) > 0 && (
                    <Badge size="xs" variant="filled" color="forensicBlue">
                      {filters.selectedRecordKinds.length + filters.selectedTimeBases.length + (filters.detectionBearing ? 1 : 0)}
                    </Badge>
                  )}
                </Group>
              </UnstyledButton>
              <Collapse in={semanticsExpanded}>
                <Stack gap="sm">
                  {recordKindEntries.length > 0 && (
                    <Box>
                      <Text size="xs" c="dimmed" fw={600} mb={4}>
                        Record role
                      </Text>
                      <Stack gap={4}>
                        {recordKindEntries.map(([kind, count]) => {
                          const copy = RECORD_KIND_LABELS[kind] || { label: kind, description: kind };
                          return (
                            <Tooltip key={kind} label={copy.description} position="right" withArrow>
                              <Checkbox
                                label={
                                  <Group gap="xs" justify="space-between" w="100%" wrap="nowrap">
                                    <Text size="xs" style={{ flex: 1 }}>{copy.label}</Text>
                                    <Text size="xs" c="dimmed">{count.toLocaleString()}</Text>
                                  </Group>
                                }
                                checked={filters.selectedRecordKinds.includes(kind)}
                                disabled={filters.detectionBearing}
                                onChange={(event) => handleRecordKindChange(kind, event.currentTarget.checked)}
                                size="xs"
                                styles={{ label: { width: '100%' } }}
                              />
                            </Tooltip>
                          );
                        })}
                      </Stack>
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
                      <Group justify="space-between" align="center" mb={4}>
                        <Text size="xs" c="dimmed" fw={600}>
                          Timestamp basis
                        </Text>
                        <SegmentedControl
                          value={filters.timeBasisMode}
                          onChange={(value) => onFiltersChange({ ...filters, timeBasisMode: value as 'include' | 'exclude' })}
                          data={[
                            { label: 'Include', value: 'include' },
                            { label: 'Exclude', value: 'exclude' },
                          ]}
                          size="xs"
                          color="forensicBlue"
                        />
                      </Group>
                      <Stack gap={4}>
                        {timeBasisEntries.map(([basis, count]) => {
                          const copy = TIME_BASIS_LABELS[basis] || { label: basis, description: basis };
                          return (
                            <Tooltip key={basis} label={copy.description} position="right" withArrow>
                              <Checkbox
                                label={
                                  <Group gap="xs" justify="space-between" w="100%" wrap="nowrap">
                                    <Text size="xs" style={{ flex: 1 }}>{copy.label}</Text>
                                    <Text size="xs" c="dimmed">{count.toLocaleString()}</Text>
                                  </Group>
                                }
                                checked={filters.selectedTimeBases.includes(basis)}
                                onChange={(event) => handleTimeBasisChange(basis, event.currentTarget.checked)}
                                size="xs"
                                styles={{ label: { width: '100%' } }}
                              />
                            </Tooltip>
                          );
                        })}
                      </Stack>
                    </Box>
                  )}

                  {(filters.selectedRecordKinds.length > 0 || filters.selectedTimeBases.length > 0 || filters.detectionBearing) && (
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
              </Collapse>
            </Box>
          ) : null}

          {/* Time Kinds - Collapsible (collapsed by default) */}
          {timeKindEntries.length > 0 && (
            <Box>
              <UnstyledButton
                w="100%"
                mb="xs"
                onClick={() => setTimeKindsExpanded(!timeKindsExpanded)}
                aria-expanded={timeKindsExpanded}
              >
                <Group gap="xs">
                  {timeKindsExpanded ? (
                    <IconChevronDown size={14} style={{ color: 'var(--mantine-color-dimmed)' }} />
                  ) : (
                    <IconChevronRight size={14} style={{ color: 'var(--mantine-color-dimmed)' }} />
                  )}
                  <Text size="xs" fw={600} c="dimmed" tt="uppercase">
                    Time Kind
                  </Text>
                  {filters.selectedTimeKinds.length > 0 && (
                    <Badge size="xs" variant="filled" color="forensicBlue">
                      {filters.selectedTimeKinds.length}
                    </Badge>
                  )}
                </Group>
              </UnstyledButton>
              <Collapse in={timeKindsExpanded}>
              <Group justify="space-between" align="center" mb="xs">
                <Text size="xs" c="dimmed" fw={600}>
                  Filter
                </Text>
                <SegmentedControl
                  value={filters.timeKindMode}
                  onChange={(value) => onFiltersChange({ ...filters, timeKindMode: value as 'include' | 'exclude' })}
                  data={[
                    { label: 'Include', value: 'include' },
                    { label: 'Exclude', value: 'exclude' },
                  ]}
                  size="xs"
                  color="forensicBlue"
                />
              </Group>
                <Stack gap={4}>
                  {timeKindEntries.map(([kind, count]) => (
                    <Checkbox
                      key={kind}
                      label={
                        <Group gap="xs" justify="space-between" w="100%">
                          <Text size="xs" style={{ flex: 1 }}>{kind}</Text>
                          <Text size="xs" c="dimmed">{count.toLocaleString()}</Text>
                        </Group>
                      }
                      checked={filters.selectedTimeKinds.includes(kind)}
                      onChange={(e) => handleTimeKindChange(kind, e.currentTarget.checked)}
                      size="xs"
                      styles={{ label: { width: '100%' } }}
                    />
                  ))}
                </Stack>
                {filters.selectedTimeKinds.length > 0 && (
                  <Button
                    variant="subtle"
                    size="xs"
                    color="gray"
                    mt="xs"
                    onClick={() => onFiltersChange({ ...filters, selectedTimeKinds: [] })}
                  >
                    Clear
                  </Button>
                )}
              </Collapse>
            </Box>
          )}

          {scanStateEntries.length > 0 && (
            <Box>
              <UnstyledButton
                w="100%"
                mb="xs"
                onClick={() => setScanStatesExpanded(!scanStatesExpanded)}
                aria-expanded={scanStatesExpanded}
              >
                <Group gap="xs">
                  {scanStatesExpanded ? (
                    <IconChevronDown size={14} style={{ color: 'var(--mantine-color-dimmed)' }} />
                  ) : (
                    <IconChevronRight size={14} style={{ color: 'var(--mantine-color-dimmed)' }} />
                  )}
                  <Text size="xs" fw={600} c="dimmed" tt="uppercase">
                    Source scan status
                  </Text>
                  {filters.selectedScanStates.length > 0 && (
                    <Badge size="xs" variant="filled" color="forensicBlue">
                      {filters.selectedScanStates.length}
                    </Badge>
                  )}
                </Group>
              </UnstyledButton>
              <Collapse in={scanStatesExpanded}>
                <Stack gap={4}>
                  {scanStateEntries.map(([state, count]) => {
                    const copy = SCAN_STATE_LABELS[state];
                    return (
                      <Tooltip key={state} label={copy.description} position="right" withArrow>
                        <Checkbox
                          label={(
                            <Group gap="xs" justify="space-between" w="100%" wrap="nowrap">
                              <Text size="xs" style={{ flex: 1 }}>{copy.label}</Text>
                              <Text size="xs" c="dimmed">{count.toLocaleString()}</Text>
                            </Group>
                          )}
                          checked={filters.selectedScanStates.includes(state)}
                          onChange={(event) => handleScanStateChange(state, event.currentTarget.checked)}
                          size="xs"
                          color={state === 'receiving' ? 'cyan' : state === 'partial' ? 'orange' : 'forensicBlue'}
                          styles={{ label: { width: '100%' } }}
                        />
                      </Tooltip>
                    );
                  })}
                </Stack>
                {filters.selectedScanStates.length > 0 && (
                  <Button
                    variant="subtle"
                    size="xs"
                    color="gray"
                    mt="xs"
                    onClick={() => onFiltersChange({ ...filters, selectedScanStates: [] })}
                  >
                    Clear
                  </Button>
                )}
              </Collapse>
            </Box>
          )}

          {/* Hostnames - only shown for multi-host cases */}
          {hostnameEntries.length > 1 && (
            <Box>
              <UnstyledButton
                w="100%"
                mb="xs"
                onClick={() => setHostnamesExpanded(!hostnamesExpanded)}
                aria-expanded={hostnamesExpanded}
              >
                <Group gap="xs">
                  {hostnamesExpanded ? (
                    <IconChevronDown size={14} style={{ color: 'var(--mantine-color-dimmed)' }} />
                  ) : (
                    <IconChevronRight size={14} style={{ color: 'var(--mantine-color-dimmed)' }} />
                  )}
                  <Text size="xs" fw={600} c="dimmed" tt="uppercase">
                    Hosts
                  </Text>
                  {filters.selectedHostnames.length > 0 && (
                    <Badge size="xs" variant="filled" color="forensicBlue">
                      {filters.selectedHostnames.length}
                    </Badge>
                  )}
                </Group>
              </UnstyledButton>
              <Collapse in={hostnamesExpanded}>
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
                      onChange={(e) => handleHostnameChange(hostname, e.currentTarget.checked)}
                      size="xs"
                      styles={{ label: { width: '100%' } }}
                    />
                  ))}
                </Stack>
                {filters.selectedHostnames.length > 0 && (
                  <Button
                    variant="subtle"
                    size="xs"
                    color="gray"
                    mt="xs"
                    onClick={() => onFiltersChange({ ...filters, selectedHostnames: [] })}
                  >
                    Clear
                  </Button>
                )}
              </Collapse>
            </Box>
          )}

          {/* Minimum Score */}
          <Box>
            <Group gap="xs" mb="xs">
              <IconFlame size={14} style={{ color: 'var(--mantine-color-forensicYellow-4)' }} />
              <Text size="xs" fw={600} c="dimmed" tt="uppercase">
                Min Score
              </Text>
              {filters.minScore > 0 && (
                <Text size="xs" c="forensicYellow.4" fw={600}>
                  {filters.minScore}+
                </Text>
              )}
            </Group>
            <Box px={10} mb="xs">
              <Slider
                value={minScoreDraft}
                onChange={setMinScoreDraft}
                onChangeEnd={(value) => onFiltersChange({ ...filters, minScore: value })}
                min={0}
                max={100}
                step={5}
                marks={[
                  { value: 0, label: '0' },
                  { value: 50, label: '50' },
                  { value: 100, label: '100' },
                ]}
                size="xs"
                color="forensicYellow"
                styles={{
                  markLabel: {
                    fontSize: 9,
                    whiteSpace: 'nowrap',
                  },
                }}
              />
            </Box>
            <Group gap="xs">
              {[0, 30, 50, 70].map((val) => (
                <Button
                  key={val}
                  size="xs"
                  variant={filters.minScore === val ? 'filled' : 'subtle'}
                  color={val === 0 ? 'gray' : 'forensicYellow'}
                  onClick={() => {
                    setMinScoreDraft(val);
                    onFiltersChange({ ...filters, minScore: val });
                  }}
                  px="xs"
                >
                  {val === 0 ? '0+' : `${val}+`}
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

          {/* Tags */}
          {Object.keys(tagCounts).length > 0 && (
            <Box>
              <Text size="xs" fw={600} c="dimmed" tt="uppercase" mb="xs">
                Tags
              </Text>
              <SegmentedControl
                value={filters.tagLogic}
                onChange={(value) => onFiltersChange({ ...filters, tagLogic: value as 'or' | 'and' })}
                data={[
                  { label: 'OR', value: 'or' },
                  { label: 'AND', value: 'and' },
                ]}
                size="xs"
                mb="xs"
              />
              <Stack gap={4}>
                {Object.entries(tagCounts).map(([tag, count]) => (
                  <Checkbox
                    key={tag}
                    label={
                      <Group gap="xs" justify="space-between" w="100%">
                        <Text size="xs" style={{ flex: 1 }}>{tag}</Text>
                        <Text size="xs" c="dimmed">{count}</Text>
                      </Group>
                    }
                    checked={filters.selectedTags.includes(tag)}
                    onChange={(e) => handleTagChange(tag, e.currentTarget.checked)}
                    size="xs"
                    styles={{ label: { width: '100%' } }}
                  />
                ))}
              </Stack>
            </Box>
          )}

          {/* Exclusion Filters - Collapsed by default */}
          {exclusionFilters.length > 0 && (
            <Box>
              <UnstyledButton
                w="100%"
                mb="xs"
                onClick={() => setExclusionsExpanded(!exclusionsExpanded)}
                aria-expanded={exclusionsExpanded}
              >
                <Group gap="xs">
                  {exclusionsExpanded ? (
                    <IconChevronDown size={14} style={{ color: 'var(--mantine-color-dimmed)' }} />
                  ) : (
                    <IconChevronRight size={14} style={{ color: 'var(--mantine-color-dimmed)' }} />
                  )}
                  <IconFilter size={14} style={{ color: 'var(--mantine-color-forensicYellow-4)' }} />
                  <Text size="xs" fw={600} c="dimmed" tt="uppercase">
                    Exclusions
                  </Text>
                  <Badge size="xs" variant="filled" color="forensicYellow">
                    {exclusionFilters.length}
                  </Badge>
                </Group>
              </UnstyledButton>
              <Collapse in={exclusionsExpanded}>
                <Stack gap={4}>
                  {exclusionFilters.map((filter) => (
                    <Group
                      key={filter.id}
                      gap="xs"
                      justify="space-between"
                      p={4}
                      style={{
                        background: 'var(--mantine-color-dark-6)',
                        borderRadius: 'var(--mantine-radius-xs)',
                      }}
                    >
                      <Text size="xs" ff="monospace" style={{ flex: 1 }} title={filter.pattern}>
                        {truncateMiddle(filter.pattern, 35)}
                      </Text>
                      <Tooltip label="Remove">
                        <ActionIcon
                          variant="subtle"
                          color="red"
                          size="xs"
                          onClick={() => onRemoveExclusionFilter(filter.id)}
                          aria-label={`Remove exclusion ${filter.pattern}`}
                        >
                          <IconTrash size={12} />
                        </ActionIcon>
                      </Tooltip>
                    </Group>
                  ))}
                </Stack>
              </Collapse>
            </Box>
          )}
        </Stack>
      </ScrollArea>
    </Box>
  );
}
