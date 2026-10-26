import { useMemo } from 'react';
import { Box, Text } from '@mantine/core';
import type { BrushSelection } from '../hooks/useAppState';
import { formatUtcDateTime } from '../utils/eventTime';
import { HISTOGRAM_BAR_GAP, HISTOGRAM_HORIZONTAL_PADDING } from '../utils/histogramLayout';
import { formatBucketLabel, formatRangeDuration } from '../utils/timelineRange';

// The axis row has the chart's padding and centres its labels the way
// the chart centres its bars, in a box at least as wide as the bars.
// A selection's range and length show over the labels: the chart
// clips anything drawn outside it.
export function HistogramAxis({
  currentBuckets,
  bucketSize,
  barWidth,
  barsWidth,
  containerWidth,
  currentSelection,
}: {
  currentBuckets: Array<{ bucket: string }>;
  bucketSize: string;
  barWidth: number;
  barsWidth: number;
  containerWidth: number;
  currentSelection: BrushSelection | null;
}) {
  // The first and last bar are named at the edges of the bars, the middle one
  // at their centre (the axis columns), and a single bar at its centre.
  const axisLabels = useMemo(() => {
    if (currentBuckets.length === 0) return [];
    const last = currentBuckets.length - 1;
    const middle = Math.floor(last / 2);
    const placed = last === 0
      ? [{ index: 0, column: 2, align: 'center' as const }]
      : [
          { index: 0, column: 1, align: 'left' as const },
          ...(middle > 0 ? [{ index: middle, column: 2, align: 'center' as const }] : []),
          { index: last, column: 3, align: 'right' as const },
        ];
    return placed.map((placement) => ({
      ...placement,
      label: formatBucketLabel(currentBuckets[placement.index].bucket, bucketSize),
    }));
  }, [currentBuckets, bucketSize]);

  if (axisLabels.length === 0) return null;
  return (
    <Box
      style={{
        position: 'relative',
        display: 'flex',
        justifyContent: 'center',
        padding: `0 ${HISTOGRAM_HORIZONTAL_PADDING / 2}px`,
        marginTop: 2,
      }}
    >
      <Box
        style={{
          display: 'grid',
          gridTemplateColumns: 'minmax(0, 1fr) minmax(0, auto) minmax(0, 1fr)',
          columnGap: 8,
          minWidth: Math.min(barsWidth, containerWidth),
          maxWidth: '100%',
        }}
      >
        {axisLabels.map(({ index, label, column, align }) => (
          <Text
            key={index}
            size="xs"
            c="dimmed"
            ff="monospace"
            truncate
            style={{
              gridColumn: column,
              textAlign: align,
              // With an even number of bars the centre lies between two:
              // the middle label moves under the centre of the one it names.
              ...(column === 2 && currentBuckets.length % 2 === 0
                ? { position: 'relative', left: -(barWidth + HISTOGRAM_BAR_GAP) / 2 }
                : null),
            }}
          >
            {label}
          </Text>
        ))}
      </Box>
      {currentSelection ? <SelectionOverlay selection={currentSelection} /> : null}
    </Box>
  );
}

// A selection's range and its length.
function SelectionOverlay({ selection }: { selection: BrushSelection }) {
  return (
    <Box
      style={{
        position: 'absolute',
        top: '50%',
        left: '50%',
        transform: 'translate(-50%, -50%)',
        display: 'flex',
        alignItems: 'center',
        gap: 8,
        background: 'var(--mantine-color-forensicBlue-9)',
        border: '1px solid var(--mantine-color-forensicBlue-5)',
        borderRadius: 4,
        padding: '0 8px',
        whiteSpace: 'nowrap',
        pointerEvents: 'none',
        zIndex: 10,
      }}
    >
      <Text size="xs" ff="monospace" c="forensicBlue.2">
        {formatUtcDateTime(selection.from, false)}
      </Text>
      <Box
        style={{
          background: 'var(--mantine-color-forensicBlue-5)',
          borderRadius: 4,
          padding: '0 6px',
        }}
      >
        <Text size="xs" fw={600} c="white">
          {formatRangeDuration(selection.from, selection.to)}
        </Text>
      </Box>
      <Text size="xs" ff="monospace" c="forensicBlue.2">
        {formatUtcDateTime(selection.to, false)}
      </Text>
    </Box>
  );
}
