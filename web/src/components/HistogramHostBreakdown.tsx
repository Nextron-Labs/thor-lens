import { useCallback, useMemo, useState } from 'react';
import { Badge, Box, Button, Checkbox, Group, Popover, ScrollArea, Stack, Text, TextInput, Tooltip } from '@mantine/core';
import { IconInfoCircle } from '@tabler/icons-react';
import type { HistogramMode } from '../hooks/useAppState';
import { getComparisonHostnameColor, NEUTRAL_HOST_COLOR } from '../theme';
import { MAX_COMPARED_HOSTS } from '../utils/hostBreakdown';

// The timeline histogram's host breakdown: how many hosts it highlights, the
// legend of the compared hosts, and the picker that chooses them.

export function HostCountBadge({
  availableHostnames,
  comparedHostnames,
}: {
  availableHostnames: string[];
  comparedHostnames: string[];
}) {
  if (availableHostnames.length <= MAX_COMPARED_HOSTS) return null;
  return (
    <Tooltip
      label={comparedHostnames.length > 0
        ? `The footer strip in each event-volume bar highlights ${comparedHostnames.length} selected ${comparedHostnames.length === 1 ? 'host' : 'hosts'}; all remaining hosts are grouped as Other.`
        : `${availableHostnames.length} hosts are in this case. Select up to four hosts to show their proportional share inside the event-volume bars.`}
      multiline
      maw={360}
      withArrow
    >
      <Badge size="sm" variant="outline" color="gray" tt="none">
        {comparedHostnames.length > 0
          ? `${comparedHostnames.length} / ${availableHostnames.length} hosts highlighted`
          : `${availableHostnames.length} hosts · no breakdown`}
      </Badge>
    </Tooltip>
  );
}

export function HostBreakdownLegend({
  comparedHostnames,
  includeOther,
  histogramMode,
}: {
  comparedHostnames: string[];
  includeOther: boolean;
  histogramMode: HistogramMode;
}) {
  if (comparedHostnames.length === 0) return null;
  return (
    <Group gap="xs" mb={5} wrap="wrap" role="group" aria-label="Host breakdown legend">
      <Text size="xs" c="dimmed">Host breakdown:</Text>
      {comparedHostnames.map((hostname) => (
        <Group key={hostname} gap={5} wrap="nowrap">
          <Box
            aria-hidden="true"
            style={{
              width: 8,
              height: 8,
              borderRadius: 2,
              background: getComparisonHostnameColor(hostname, comparedHostnames),
            }}
          />
          <Text size="xs" ff="monospace" maw={180} truncate title={hostname}>{hostname}</Text>
        </Group>
      ))}
      {includeOther ? (
        <Group gap={5} wrap="nowrap">
          <Box
            aria-hidden="true"
            style={{ width: 8, height: 8, borderRadius: 2, background: NEUTRAL_HOST_COLOR }}
          />
          <Text size="xs" c="dimmed">Other hosts</Text>
        </Group>
      ) : null}
      {histogramMode === 'score' ? (
        <Text size="xs" c="dimmed">· proportional host shares are shown in Event volume</Text>
      ) : (
        <Text size="xs" c="dimmed">· strip shows share within each bar</Text>
      )}
    </Group>
  );
}

export function HostBreakdownPicker({
  availableHostnames,
  comparedHostnames,
  onComparedHostnamesChange,
}: {
  availableHostnames: string[];
  comparedHostnames: string[];
  onComparedHostnamesChange: (hostnames: string[]) => void;
}) {
  const [hostComparisonOpened, setHostComparisonOpened] = useState(false);
  const [hostComparisonSearch, setHostComparisonSearch] = useState('');
  const comparedHostnameSet = useMemo(() => new Set(comparedHostnames), [comparedHostnames]);
  const filteredComparisonHostnames = useMemo(() => {
    const query = hostComparisonSearch.trim().toLowerCase();
    if (!query) return availableHostnames;
    return availableHostnames.filter((hostname) => hostname.toLowerCase().includes(query));
  }, [availableHostnames, hostComparisonSearch]);
  const toggleComparedHostname = useCallback((hostname: string, checked: boolean) => {
    if (checked) {
      if (comparedHostnames.length >= MAX_COMPARED_HOSTS) return;
      onComparedHostnamesChange([...comparedHostnames, hostname]);
      return;
    }
    onComparedHostnamesChange(
      comparedHostnames.filter((candidate) => candidate !== hostname),
    );
  }, [comparedHostnames, onComparedHostnamesChange]);

  // A case with one host has nothing to compare.
  if (availableHostnames.length <= 1) return null;
  return (
    <Stack gap={2}>
      <Group gap={4} wrap="nowrap">
        <Text size="xs" c="dimmed">Host breakdown</Text>
        <Tooltip
          label="Select up to four hosts to show their proportional share in the footer strip of each event-volume bar. Unselected hosts are grouped as Other."
          multiline
          maw={360}
          withArrow
        >
          <IconInfoCircle size={12} color="var(--mantine-color-dimmed)" />
        </Tooltip>
      </Group>
      <Popover
        opened={hostComparisonOpened}
        onChange={(opened) => {
          setHostComparisonOpened(opened);
          if (!opened) setHostComparisonSearch('');
        }}
        position="bottom-start"
        width={330}
        shadow="md"
        withArrow
        withinPortal
      >
        <Popover.Target>
          <Button
            variant="default"
            size="xs"
            onClick={() => setHostComparisonOpened((opened) => !opened)}
            aria-label={`Choose hosts for breakdown. ${comparedHostnames.length} of ${availableHostnames.length} hosts selected.`}
            aria-expanded={hostComparisonOpened}
            style={{ width: 190, justifyContent: 'space-between' }}
          >
            <Group gap={6} wrap="nowrap">
              {comparedHostnames.slice(0, MAX_COMPARED_HOSTS).map((hostname) => (
                <Box
                  key={hostname}
                  aria-hidden="true"
                  style={{
                    width: 7,
                    height: 7,
                    borderRadius: 2,
                    background: getComparisonHostnameColor(
                      hostname,
                      comparedHostnames,
                    ),
                  }}
                />
              ))}
              <Text size="xs" truncate>
                {comparedHostnames.length > 0
                  ? `${comparedHostnames.length} selected`
                  : 'Select up to 4'}
              </Text>
            </Group>
          </Button>
        </Popover.Target>
        <Popover.Dropdown>
          <Stack gap="xs">
            <Box>
              <Text size="sm" fw={600}>Host breakdown</Text>
              <Text size="xs" c="dimmed">
                Select up to four named hosts. Each event-volume bar shows their
                proportional share; unselected hosts are grouped as Other.
              </Text>
            </Box>
            <TextInput
              value={hostComparisonSearch}
              onChange={(event) => setHostComparisonSearch(event.currentTarget.value)}
              placeholder="Search hosts"
              aria-label="Search hosts for breakdown"
              size="xs"
              autoFocus
            />
            <ScrollArea.Autosize mah={220} type="auto">
              <Stack gap={4}>
                {filteredComparisonHostnames.length > 0 ? (
                  filteredComparisonHostnames.map((hostname) => {
                    const checked = comparedHostnameSet.has(hostname);
                    const disabled = !checked
                      && comparedHostnames.length >= MAX_COMPARED_HOSTS;
                    return (
                      <Checkbox
                        key={hostname}
                        checked={checked}
                        disabled={disabled}
                        onChange={(event) => toggleComparedHostname(
                          hostname,
                          event.currentTarget.checked,
                        )}
                        label={(
                          <Group gap={6} wrap="nowrap">
                            <Box
                              aria-hidden="true"
                              style={{
                                width: 8,
                                height: 8,
                                borderRadius: 2,
                                background: checked
                                  ? getComparisonHostnameColor(
                                    hostname,
                                    comparedHostnames,
                                  )
                                  : NEUTRAL_HOST_COLOR,
                              }}
                            />
                            <Text size="xs" ff="monospace" truncate>{hostname}</Text>
                          </Group>
                        )}
                        size="xs"
                        classNames={{ body: 'timeline-touch-checkbox', label: 'timeline-touch-target timeline-touch-label' }}
                      />
                    );
                  })
                ) : (
                  <Text size="xs" c="dimmed">No matching host</Text>
                )}
              </Stack>
            </ScrollArea.Autosize>
            <Group justify="space-between" gap="xs">
              <Text size="xs" c="dimmed">
                {comparedHostnames.length} / {MAX_COMPARED_HOSTS} selected
              </Text>
              <Button
                variant="subtle"
                color="gray"
                size="compact-xs"
                className="timeline-touch-target"
                disabled={comparedHostnames.length === 0}
                onClick={() => onComparedHostnamesChange([])}
              >
                Clear
              </Button>
            </Group>
          </Stack>
        </Popover.Dropdown>
      </Popover>
    </Stack>
  );
}
