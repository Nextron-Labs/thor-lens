import { useState, useEffect } from 'react';
import {
  ActionIcon,
  Badge,
  Box,
  Button,
  Divider,
  Group,
  Kbd,
  Modal,
  NumberInput,
  ScrollArea,
  Stack,
  Table,
  Tabs,
  Text,
  Tooltip,
} from '@mantine/core';
import { DateInput } from '@mantine/dates';
import {
  IconChevronDown,
  IconChevronRight,
  IconClock,
  IconFilter,
  IconKeyboard,
  IconRobot,
  IconSettings,
  IconTrash,
} from '@tabler/icons-react';
import type { ExclusionFilter, MCPInfo, UIConfig } from '../api/types';
import { ConnectAIPanel } from './ConnectAIPanel';

// Truncate string in the middle, showing start and end
function truncateMiddle(str: string, maxLength: number = 60): string {
  if (!str || str.length <= maxLength) return str;
  const half = Math.floor((maxLength - 3) / 2);
  return str.slice(0, half) + '...' + str.slice(-half);
}

// Exclusion filter item component with expand/collapse
function ExclusionFilterItem({ 
  filter, 
  onRemove 
}: { 
  filter: ExclusionFilter; 
  onRemove: () => void;
}) {
  const [isExpanded, setIsExpanded] = useState(false);
  const needsTruncation = filter.pattern.length > 60;
  
  return (
    <Box
      p="xs"
      style={{
        background: 'var(--mantine-color-dark-6)',
        borderRadius: 'var(--mantine-radius-sm)',
        border: '1px solid var(--mantine-color-dark-5)',
      }}
    >
      <Group justify="space-between" wrap="nowrap">
        <Group gap="xs" wrap="nowrap" style={{ flex: 1, overflow: 'hidden' }}>
          {needsTruncation && (
            <ActionIcon 
              variant="subtle" 
              color="gray" 
              size="xs"
              onClick={() => setIsExpanded(!isExpanded)}
              aria-label={isExpanded ? 'Collapse exclusion pattern' : 'Expand exclusion pattern'}
              aria-expanded={isExpanded}
            >
              {isExpanded ? <IconChevronDown size={12} /> : <IconChevronRight size={12} />}
            </ActionIcon>
          )}
          <Box style={{ flex: 1, overflow: 'hidden' }}>
            {!isExpanded ? (
              <Text 
                size="xs" 
                ff="monospace" 
                title={filter.pattern}
                style={{ 
                  overflow: 'hidden',
                  textOverflow: 'ellipsis',
                  whiteSpace: 'nowrap',
                }}
              >
                {truncateMiddle(filter.pattern, 70)}
              </Text>
            ) : (
              <Text size="xs" ff="monospace" style={{ wordBreak: 'break-all' }}>
                {filter.pattern}
              </Text>
            )}
            <Text size="xs" c="dimmed">
              {filter.filter_type === 'path' ? 'Path filter' : 'Entity filter'}
            </Text>
          </Box>
        </Group>
        <Tooltip label="Remove filter">
          <ActionIcon 
            variant="subtle" 
            color="red" 
            size="sm"
            onClick={onRemove}
            aria-label={`Remove exclusion ${filter.pattern}`}
          >
            <IconTrash size={14} />
          </ActionIcon>
        </Tooltip>
      </Group>
    </Box>
  );
}

interface SettingsModalProps {
  opened: boolean;
  config: UIConfig;
  exclusionFilters: ExclusionFilter[];
  mcpInfo?: MCPInfo;
  activeCaseName?: string;
  onClose: () => void;
  onSave: (config: UIConfig) => void;
  onRemoveExclusionFilter: (id: number) => void;
  onClearAllTags: () => void;
}

// All keyboard shortcuts for reference
const SHORTCUTS = [
  { key: '↑', altKey: null, description: 'Previous event' },
  { key: '↓', altKey: null, description: 'Next event' },
  { key: '←', altKey: null, description: 'Hide detail pane' },
  { key: '→', altKey: null, description: 'Show detail pane' },
  { key: 'b', altKey: null, description: 'Toggle bookmark' },
  { key: 't', altKey: null, description: 'Focus tag input' },
  { key: '/', altKey: null, description: 'Focus search' },
  { key: 'd', altKey: null, description: 'Clear brush selection' },
  { key: 'c', altKey: null, description: 'Clear search' },
  { key: 'f', altKey: null, description: 'Add entity to exclusion filters' },
  { key: 'p', altKey: null, description: 'Add parent path to exclusion filters' },
  { key: 'Esc', altKey: null, description: 'Hide detail pane' },
];

export function SettingsModal({ 
  opened, 
  config, 
  exclusionFilters,
  mcpInfo,
  activeCaseName,
  onClose, 
  onSave,
  onRemoveExclusionFilter,
  onClearAllTags,
}: SettingsModalProps) {
  const [minDate, setMinDate] = useState<Date | null>(null);
  const [futureDays, setFutureDays] = useState<number | string>(7);
  const [activeTab, setActiveTab] = useState<string | null>('general');

  useEffect(() => {
    if (config.timeline_min_date) {
      setMinDate(new Date(config.timeline_min_date));
    } else {
      setMinDate(null);
    }
    if (config.timeline_future_days < 0) {
      setFutureDays('');
    } else {
      setFutureDays(config.timeline_future_days);
    }
  }, [config]);

  const handleSave = () => {
    onSave({
      timeline_min_date: minDate ? minDate.toISOString().slice(0, 10) + 'T00:00:00Z' : '',
      timeline_future_days: typeof futureDays === 'number' ? futureDays : -1,
    });
  };

  const handleShowAll = () => {
    setMinDate(null);
    setFutureDays('');
  };

  const handleClearAllTags = () => {
    const confirmed = window.confirm(
      'Clear all human tags for every event? AI tags will be kept. This cannot be undone.'
    );
    if (confirmed) {
      onClearAllTags();
    }
  };

  return (
    <Modal
      opened={opened}
      onClose={onClose}
      title={
        <Group gap="xs">
          <IconSettings size={18} />
          <Text fw={600}>Settings</Text>
        </Group>
      }
      size="xl"
      closeButtonProps={{ 'aria-label': 'Close settings' }}
      styles={{
        title: { fontWeight: 600 },
        body: { padding: 0 },
      }}
    >
      <Tabs 
        value={activeTab} 
        onChange={setActiveTab}
        orientation="vertical"
        styles={{
          root: { display: 'flex', minHeight: 450 },
          list: { 
            borderRight: '1px solid var(--mantine-color-dark-5)',
            paddingRight: 0,
            width: 160,
            flexShrink: 0,
          },
          tab: {
            justifyContent: 'flex-start',
            padding: '10px 12px',
            borderRadius: 0,
            '&[data-active]': {
              background: 'var(--mantine-color-dark-6)',
              borderRight: '2px solid var(--mantine-color-forensicBlue-5)',
            },
          },
          panel: {
            padding: 16,
            flex: 1,
          },
        }}
      >
        <Tabs.List>
          <Tabs.Tab value="general" leftSection={<IconClock size={16} />}>
            General
          </Tabs.Tab>
          <Tabs.Tab value="shortcuts" leftSection={<IconKeyboard size={16} />}>
            Shortcuts
          </Tabs.Tab>
          <Tabs.Tab 
            value="exclusions" 
            leftSection={<IconFilter size={16} />}
            rightSection={
              exclusionFilters.length > 0 ? (
                <Badge size="xs" variant="filled" color="forensicYellow">
                  {exclusionFilters.length}
                </Badge>
              ) : null
            }
          >
            Exclusions
          </Tabs.Tab>
          <Tabs.Tab value="mcp" leftSection={<IconRobot size={16} />}>
            Connect AI
          </Tabs.Tab>
        </Tabs.List>

        {/* General Tab */}
        <Tabs.Panel value="general">
          <Stack gap="md">
            <Box>
              <Text size="sm" fw={600} mb="xs">Time Range Settings</Text>
              <Text size="xs" c="dimmed" mb="md">
                Configure the timeline range for evidence with incident or artifact timestamps.
                Evidence without timeline time remains in the default table until you select a From or To date.
              </Text>
            </Box>

            <Box>
              <Text size="xs" fw={500} mb={4}>
                Timeline Minimum Date
              </Text>
              <Text size="xs" c="dimmed" mb="xs">
                Timeline points before this date are excluded from the timeline and default table.
              </Text>
              <DateInput
                value={minDate}
                onChange={setMinDate}
                placeholder="Select date"
                clearable
                valueFormat="YYYY-MM-DD"
                size="sm"
              />
            </Box>

            <Divider />

            <Box>
              <Text size="xs" fw={500} mb={4}>
                Future Days Buffer
              </Text>
              <Text size="xs" c="dimmed" mb="xs">
                Exclude timeline points more than this many days in the future.
              </Text>
              <NumberInput
                value={futureDays}
                onChange={setFutureDays}
                min={0}
                max={365}
                placeholder="Days"
                size="sm"
                suffix=" days"
                styles={{
                  input: { width: 120 },
                }}
              />
            </Box>

            <Divider />

            <Box>
              <Text size="xs" fw={500} mb={4}>
                Tags
              </Text>
              <Text size="xs" c="dimmed" mb="xs">
                Remove human-applied tags. AI tags and protected case-decision tags are kept.
              </Text>
              <Button variant="light" color="red" size="xs" onClick={handleClearAllTags}>
                Clear human tags
              </Button>
            </Box>

            <Divider />

            <Group justify="space-between" mt="md">
              <Button variant="light" color="forensicYellow" onClick={handleShowAll}>
                Show All
              </Button>
              <Group gap="xs">
                <Button variant="subtle" color="gray" onClick={onClose}>
                  Cancel
                </Button>
                <Button color="forensicBlue" onClick={handleSave}>
                  Save Settings
                </Button>
              </Group>
            </Group>
          </Stack>
        </Tabs.Panel>

        {/* Shortcuts Tab */}
        <Tabs.Panel value="shortcuts">
          <Stack gap="md">
            <Box>
              <Text size="sm" fw={600} mb="xs">Keyboard Shortcuts</Text>
              <Text size="xs" c="dimmed" mb="md">
                Quick access keys for common actions. Shortcuts are active when not focused on an input field.
              </Text>
            </Box>

            <ScrollArea h={300}>
              <Table 
                striped 
                highlightOnHover
                styles={{
                  th: { fontSize: 11, textTransform: 'uppercase', color: 'var(--mantine-color-dimmed)' },
                  td: { padding: '8px 12px' },
                }}
              >
                <Table.Thead>
                  <Table.Tr>
                    <Table.Th w={100}>Key</Table.Th>
                    <Table.Th>Action</Table.Th>
                  </Table.Tr>
                </Table.Thead>
                <Table.Tbody>
                  {SHORTCUTS.map((shortcut, i) => (
                    <Table.Tr key={i}>
                      <Table.Td>
                        <Kbd size="sm">{shortcut.key}</Kbd>
                      </Table.Td>
                      <Table.Td>
                        <Text size="sm">{shortcut.description}</Text>
                      </Table.Td>
                    </Table.Tr>
                  ))}
                </Table.Tbody>
              </Table>
            </ScrollArea>
          </Stack>
        </Tabs.Panel>

        {/* Exclusion Filters Tab */}
        <Tabs.Panel value="exclusions">
          <Stack gap="md">
            <Box>
              <Text size="sm" fw={600} mb="xs">Exclusion Filters</Text>
              <Text size="xs" c="dimmed" mb="md">
                Patterns to exclude from search results. Use <Kbd size="xs">f</Kbd> to add the current entity 
                or <Kbd size="xs">p</Kbd> to add its parent path.
              </Text>
            </Box>

            {exclusionFilters.length === 0 ? (
              <Box 
                p="xl" 
                style={{ 
                  background: 'var(--mantine-color-dark-6)', 
                  borderRadius: 'var(--mantine-radius-sm)',
                  textAlign: 'center',
                }}
              >
                <Text size="sm" c="dimmed">
                  No exclusion filters active.
                </Text>
                <Text size="xs" c="dimmed" mt="xs">
                  Select an event and press <Kbd size="xs">f</Kbd> to add its entity to exclusions.
                </Text>
              </Box>
            ) : (
              <ScrollArea h={320}>
                <Stack gap="xs">
                  {exclusionFilters.map((filter) => (
                    <ExclusionFilterItem
                      key={filter.id}
                      filter={filter}
                      onRemove={() => onRemoveExclusionFilter(filter.id)}
                    />
                  ))}
                </Stack>
              </ScrollArea>
            )}
          </Stack>
        </Tabs.Panel>

        <Tabs.Panel value="mcp" p={0}>
          <ScrollArea.Autosize mah="min(72vh, 760px)" type="auto">
            <Box p="md">
              <ConnectAIPanel info={mcpInfo} activeCaseName={activeCaseName} />
            </Box>
          </ScrollArea.Autosize>
        </Tabs.Panel>
      </Tabs>
    </Modal>
  );
}
