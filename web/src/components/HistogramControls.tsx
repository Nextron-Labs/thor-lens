import { useMemo } from 'react';
import { ActionIcon, Button, Group, SegmentedControl, Select, Stack, Text, Tooltip } from '@mantine/core';
import {
  IconArrowLeft,
  IconArrowRight,
  IconChartBar,
  IconFlame,
  IconRefresh,
  IconX,
} from '@tabler/icons-react';
import type {
  BucketSizeAvailability,
  BucketSizeOption,
  ConcreteBucketSize,
  HistogramMode,
} from '../hooks/useAppState';
import { lastDaysRange, lastMonthsRange } from '../utils/timelineRange';

// The controls under the timeline histogram.

const BUCKET_SIZE_OPTIONS: Array<{ value: BucketSizeOption; label: string }> = [
  { value: 'auto', label: 'Auto' },
  { value: 'minute', label: 'Minutes' },
  { value: 'hour', label: 'Hours' },
  { value: 'day', label: 'Days' },
  { value: 'week', label: 'Weeks' },
  { value: 'month', label: 'Months' },
  { value: 'year', label: 'Years' },
];

const BUCKET_SIZE_LABELS = Object.fromEntries(
  BUCKET_SIZE_OPTIONS.map(({ value, label }) => [value, label]),
) as Record<BucketSizeOption, string>;

export function BucketSizeSelect({
  bucketSize,
  bucketSizeOverride,
  bucketSizeAvailability,
  onBucketSizeChange,
}: {
  bucketSize: string;
  bucketSizeOverride: BucketSizeOption;
  bucketSizeAvailability: BucketSizeAvailability;
  onBucketSizeChange: (size: BucketSizeOption) => void;
}) {
  const bucketSizeOptions = useMemo(
    () => BUCKET_SIZE_OPTIONS.map((option) => {
      if (option.value === 'auto') {
        const automaticUnit = BUCKET_SIZE_LABELS[bucketSize as BucketSizeOption] || bucketSize;
        return { ...option, label: `Auto · ${automaticUnit}` };
      }
      const disabled = !bucketSizeAvailability[option.value as ConcreteBucketSize];
      return {
        ...option,
        disabled,
        label: disabled ? `${option.label} — zoom in` : option.label,
      };
    }),
    [bucketSize, bucketSizeAvailability],
  );

  return (
    <Stack gap={2}>
      <Text size="xs" c="dimmed">Bar size</Text>
      <Select
        aria-label="Bar size"
        value={bucketSizeOverride}
        onChange={(value) => onBucketSizeChange((value || 'auto') as BucketSizeOption)}
        data={bucketSizeOptions}
        size="xs"
        allowDeselect={false}
        styles={{
          input: {
            width: 150,
            fontSize: 12,
          },
        }}
      />
    </Stack>
  );
}

export function ViewToggle({
  histogramMode,
  onHistogramModeChange,
}: {
  histogramMode: HistogramMode;
  onHistogramModeChange: (mode: HistogramMode) => void;
}) {
  return (
    <Stack gap={2}>
      <Text size="xs" c="dimmed">View</Text>
      <SegmentedControl
        value={histogramMode}
        onChange={(value) => onHistogramModeChange(value as HistogramMode)}
        data={[
          {
            label: (
              <Group gap={4} wrap="nowrap">
                <IconChartBar size={12} />
                <span>Event volume</span>
              </Group>
            ),
            value: 'count',
          },
          {
            label: (
              <Group gap={4} wrap="nowrap">
                <IconFlame size={12} />
                <span>Total score</span>
              </Group>
            ),
            value: 'score',
          },
        ]}
        size="xs"
        classNames={{ label: 'timeline-touch-target timeline-touch-label' }}
        color={histogramMode === 'score' ? 'forensicYellow' : 'forensicBlue'}
      />
    </Stack>
  );
}

export function SelectionButtons({
  canNavigateSelectionBack,
  canNavigateSelectionForward,
  onNavigateSelectionBack,
  onNavigateSelectionForward,
  hasSelection,
  onClearSelection,
}: {
  canNavigateSelectionBack: boolean;
  canNavigateSelectionForward: boolean;
  onNavigateSelectionBack: () => void;
  onNavigateSelectionForward: () => void;
  hasSelection: boolean;
  onClearSelection: () => void;
}) {
  return (
    <>
      <Group gap={2}>
        <Tooltip label="Back to previous selection" withArrow>
          <ActionIcon
            variant="subtle"
            size={30}
            color="gray"
            disabled={!canNavigateSelectionBack}
            onClick={onNavigateSelectionBack}
            aria-label="Back to previous selection"
          >
            <IconArrowLeft size={16} />
          </ActionIcon>
        </Tooltip>
        <Tooltip label="Forward to next selection" withArrow>
          <ActionIcon
            variant="subtle"
            size={30}
            color="gray"
            disabled={!canNavigateSelectionForward}
            onClick={onNavigateSelectionForward}
            aria-label="Forward to next selection"
          >
            <IconArrowRight size={16} />
          </ActionIcon>
        </Tooltip>
      </Group>

      {hasSelection && (
        <Button
          variant="subtle"
          size="xs"
          color="gray"
          leftSection={<IconX size={14} />}
          onClick={onClearSelection}
        >
          Clear Selection
        </Button>
      )}
    </>
  );
}

export function RangePresets({
  presetAnchor,
  onDateRangeChange,
  onShowCaseRange,
  configuredWindowDescription,
}: {
  presetAnchor: Date;
  onDateRangeChange: (from: string | null, to: string | null) => void;
  onShowCaseRange: () => void;
  // The configured date window, which Case range shows.
  configuredWindowDescription: string;
}) {
  const setLastDays = (days: number) => {
    const range = lastDaysRange(presetAnchor, days);
    onDateRangeChange(range.from, range.to);
  };

  const setLast3Months = () => {
    const range = lastMonthsRange(presetAnchor, 3);
    onDateRangeChange(range.from, range.to);
  };

  const anchorDescription = `Whole UTC days ending on ${presetAnchor.toISOString().slice(0, 10)}`;

  return (
    <Stack gap={2}>
      <Text size="xs" c="dimmed">Range</Text>
      <Group gap={4}>
        <Button
          variant="subtle"
          size="xs"
          color="gray"
          onClick={() => setLastDays(2)}
          title={anchorDescription}
        >
          Last 2 days
        </Button>
        <Button
          variant="subtle"
          size="xs"
          color="gray"
          onClick={() => setLastDays(7)}
          title={anchorDescription}
        >
          Last 7 days
        </Button>
        <Button
          variant="subtle"
          size="xs"
          color="gray"
          onClick={() => setLastDays(30)}
          title={anchorDescription}
        >
          Last 30 days
        </Button>
        <Button
          variant="subtle"
          size="xs"
          color="gray"
          onClick={setLast3Months}
          title={anchorDescription}
        >
          Last 3 months
        </Button>
        <Button
          variant="subtle"
          size="xs"
          color="gray"
          leftSection={<IconRefresh size={14} />}
          onClick={onShowCaseRange}
          title={`The configured date window: ${configuredWindowDescription}`}
          aria-label={`Show the configured date window, ${configuredWindowDescription}`}
        >
          Case range
        </Button>
      </Group>
    </Stack>
  );
}
