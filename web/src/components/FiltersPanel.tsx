import { useEffect, useState } from 'react';
import { Box, TextInput, Text, Checkbox, Stack, Group, Button, SegmentedControl, ScrollArea, Slider, Collapse, Badge, ActionIcon, Tooltip, CloseButton, Loader, UnstyledButton } from '@mantine/core';
import { IconSearch, IconFlame, IconFilter, IconChevronDown, IconChevronRight, IconTrash, IconBookmark, IconTag, IconRefresh, IconMessageCircle, IconRobot, IconUser } from '@tabler/icons-react';
import type { Filters } from '../hooks/useAppState';
import type { AnnotationCategory, ExclusionFilter } from '../api/types';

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
  timeKindCounts: Record<string, number>;
  tagCounts: Record<string, number>;
  hostnames: string[];
  exclusionFilters: ExclusionFilter[];
  searchInputRef: React.RefObject<HTMLInputElement>;
  onFiltersChange: (filters: Filters) => void;
  onSearch: () => void;
  onRefresh: () => void;
  refreshing: boolean;
  onRemoveExclusionFilter: (id: number) => void;
}

const ANNOTATION_ORIGIN_GROUPS = [
  { category: 'human', label: 'Human', color: 'forensicGreen', icon: IconUser },
  { category: 'agent', label: 'AI', color: 'forensicBlue', icon: IconRobot },
] as const;

export function FiltersPanel({
  filters,
  objectTypeCounts,
  objectTypeCountsLoading,
  timeKindCounts,
  tagCounts,
  hostnames,
  exclusionFilters,
  searchInputRef,
  onFiltersChange,
  onSearch,
  onRefresh,
  refreshing,
  onRemoveExclusionFilter,
}: FiltersPanelProps) {
  const [exclusionsExpanded, setExclusionsExpanded] = useState(false);
  const [typesExpanded, setTypesExpanded] = useState(false);
  const [timeKindsExpanded, setTimeKindsExpanded] = useState(false);
  const [hostnamesExpanded, setHostnamesExpanded] = useState(false);
  const [minScoreDraft, setMinScoreDraft] = useState(filters.minScore);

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

  const handleHostnameChange = (hostname: string, checked: boolean) => {
    const newHostnames = checked
      ? [...filters.selectedHostnames, hostname]
      : filters.selectedHostnames.filter(h => h !== hostname);
    onFiltersChange({ ...filters, selectedHostnames: newHostnames });
  };

  const handleTagChange = (tag: string, checked: boolean) => {
    const newTags = checked
      ? [...filters.selectedTags, tag]
      : filters.selectedTags.filter(t => t !== tag);
    onFiltersChange({ ...filters, selectedTags: newTags });
  };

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
        <Tooltip label="Refresh events and annotations">
          <ActionIcon
            variant="light"
            color="forensicBlue"
            size="input-xs"
            onClick={onRefresh}
            loading={refreshing}
            aria-label="Refresh events and annotations"
          >
            <IconRefresh size={14} />
          </ActionIcon>
        </Tooltip>
      </Group>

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
              {objectTypeCountsLoading ? (
                <Group justify="center" py="sm">
                  <Loader size="xs" color="forensicBlue" aria-label="Loading object type counts" />
                </Group>
              ) : (
                <Stack gap={4}>
                  {Object.entries(objectTypeCounts).map(([type, count]) => (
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

          {/* Time Kinds - Collapsible (collapsed by default) */}
          {Object.keys(timeKindCounts).length > 0 && (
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
                  {Object.entries(timeKindCounts).map(([kind, count]) => (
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

          {/* Hostnames - only shown for multi-host cases */}
          {hostnames.length > 1 && (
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
                    Hostnames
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
                  {hostnames.map((hostname) => (
                    <Checkbox
                      key={hostname}
                      label={
                        <Text size="xs">{hostname}</Text>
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
