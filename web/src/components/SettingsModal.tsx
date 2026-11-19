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
  Paper,
  ScrollArea,
  Stack,
  Table,
  Tabs,
  Text,
  Tooltip,
} from '@mantine/core';
import { DateInput } from '@mantine/dates';
import {
  IconAlertTriangle,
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
import { SHORTCUTS, shortcutKeyLabel } from '../hooks/shortcuts';
import { useDeleteHumanTags } from '../hooks/useDeleteHumanTags';
import { exclusionOrigin } from '../utils/exclusionMatches';
import { ConnectAIPanel } from './ConnectAIPanel';
import { DeleteHumanTagsModal } from './DeleteHumanTagsModal';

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
  const origin = exclusionOrigin(filter);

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
            {/* Both filter types match the same way, so the line says who
                saved the filter instead. */}
            <Text size="xs" c={origin.agent ? 'forensicBlue.3' : 'dimmed'}>
              {origin.label}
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
  const deleteTags = useDeleteHumanTags();

  // The form shows the saved settings each time the dialog opens, so that
  // Cancel discards what was not saved, a reset of the time window among it.
  useEffect(() => {
    if (!opened) return;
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
  }, [config, opened]);

  const handleSave = () => {
    onSave({
      timeline_min_date: minDate ? minDate.toISOString().slice(0, 10) + 'T00:00:00Z' : '',
      timeline_future_days: typeof futureDays === 'number' ? futureDays : -1,
    });
  };

  // Like the other fields, the reset waits for Save Settings.
  const handleResetTimeWindow = () => {
    setMinDate(null);
    setFutureDays('');
  };

  const confirmDeleteTags = () => {
    deleteTags.close();
    onClearAllTags();
  };

  return (
    <Modal
      opened={opened}
      onClose={onClose}
      // The tag deletion's confirmation handles Escape and the focus while
      // it is open above this dialog.
      closeOnEscape={!deleteTags.opened}
      trapFocus={!deleteTags.opened}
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
        classNames={{ tab: 'settings-tab' }}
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
          <Tabs.Tab
            value="danger"
            leftSection={<IconAlertTriangle size={16} />}
            style={{ color: 'var(--mantine-color-red-4)' }}
          >
            Danger zone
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
                aria-label="Timeline minimum date"
                placeholder="Select date"
                clearable
                valueFormat="YYYY-MM-DD"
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
                aria-label="Future days buffer"
                placeholder="Days"
                suffix=" days"
                styles={{
                  root: { width: 120 },
                }}
              />
            </Box>

            <Divider />

            <Box>
              <Button variant="light" color="forensicYellow" size="xs" onClick={handleResetTimeWindow}>
                Reset time window
              </Button>
              <Text size="xs" c="dimmed" mt="xs">
                Clears the minimum date and the future days buffer. Save Settings applies it; Cancel keeps the saved window.
              </Text>
            </Box>

            <Divider />

            <Group justify="flex-end" gap="xs" mt="md">
              <Button variant="subtle" color="gray" onClick={onClose}>
                Cancel
              </Button>
              <Button color="forensicBlue" onClick={handleSave}>
                Save Settings
              </Button>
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
                  {SHORTCUTS.map((shortcut) => (
                    <Table.Tr key={shortcut.handler}>
                      <Table.Td>
                        <Group gap={4}>
                          {shortcut.keys.map((key) => (
                            <Kbd key={key} size="sm">{shortcutKeyLabel(key)}</Kbd>
                          ))}
                        </Group>
                      </Table.Td>
                      <Table.Td>
                        <Text size="sm">{shortcut.label}</Text>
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

        {/* Danger Zone Tab: actions that permanently delete case data */}
        <Tabs.Panel value="danger">
          <Stack gap="md">
            <Box>
              <Text size="sm" fw={600} c="red.4" mb="xs">Danger zone</Text>
              <Text size="xs" c="dimmed">
                These actions permanently delete data from the open case.
              </Text>
            </Box>

            <Paper p={{ base: 'xs', sm: 'md' }} withBorder style={{ borderColor: 'var(--mantine-color-red-8)' }}>
              <Group justify="space-between" align="flex-start" gap="sm">
                <Box style={{ flex: '1 1 160px', minWidth: 0 }}>
                  <Text size="sm" fw={600}>Delete human tags</Text>
                  <Text size="xs" c="dimmed" mt={4}>
                    Deletes every tag an analyst added to an event in this case. Tags added by AI agents and the case:not-relevant tag of dismissed events are kept. This cannot be undone.
                  </Text>
                </Box>
                <Button variant="outline" color="red" size="xs" onClick={deleteTags.open}>
                  Delete human tags…
                </Button>
              </Group>
            </Paper>
          </Stack>
          <DeleteHumanTagsModal
            opened={deleteTags.opened}
            count={deleteTags.count}
            onClose={deleteTags.close}
            onConfirm={confirmDeleteTags}
          />
        </Tabs.Panel>
      </Tabs>
    </Modal>
  );
}
