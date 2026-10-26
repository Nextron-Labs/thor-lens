import { memo } from 'react';
import { Box, Tooltip } from '@mantine/core';
import type { ScoreBucket, TimeBucket } from '../api/types';
import { CountBucketTooltip, ScoreBucketTooltip } from './HistogramTooltips';

const SELECTED_BAR_OUTLINE = '1px solid var(--mantine-color-gray-1)';
export const HOST_BREAKDOWN_HEIGHT = 6;
// A bucket's type and host counts are only in its details: show them on
// keyboard focus and touch as well as on mouse hover.
const BUCKET_TOOLTIP_EVENTS = { hover: true, focus: true, touch: true };

// What one bar shows. It depends only on the loaded buckets and the display
// options, so dragging a selection or moving focus does not rebuild it.
export type HistogramBarModel = {
  key: string;
  ariaLabel: string;
  baselineHeight: string;
  baselineMinHeight: number;
  baselineOpacity: number;
  height: string;
  minHeight: number;
  color: string;
  hostStrip: Array<{ key: string; count: number; color: string }>;
} & (
  | { mode: 'count'; bucket: TimeBucket; totalBucket: TimeBucket }
  | { mode: 'score'; bucket: ScoreBucket; totalBucket: ScoreBucket }
);

interface HistogramBarProps {
  model: HistogramBarModel;
  index: number;
  width: number;
  tabbable: boolean;
  selected: boolean;
  dimmed: boolean;
  dragging: boolean;
  bucketSize: string;
  comparedHostnames: string[];
  includeOther: boolean;
  registerBucket: (index: number, node: HTMLDivElement | null) => void;
  onFocusBucket: (index: number) => void;
  onBucketKeyDown: (event: React.KeyboardEvent<HTMLDivElement>, index: number) => void;
}

// A histogram can hold more than a thousand bars. Each one re-renders only when
// its own props change, such as entering the selection or becoming tabbable.
export const HistogramBar = memo(function HistogramBar({
  model,
  index,
  width,
  tabbable,
  selected,
  dimmed,
  dragging,
  bucketSize,
  comparedHostnames,
  includeOther,
  registerBucket,
  onFocusBucket,
  onBucketKeyDown,
}: HistogramBarProps) {
  return (
    <Tooltip
      label={model.mode === 'count' ? (
        <CountBucketTooltip
          bucket={model.bucket}
          totalBucket={model.totalBucket}
          bucketSize={bucketSize}
          comparedHostnames={comparedHostnames}
          includeOther={includeOther}
        />
      ) : (
        <ScoreBucketTooltip
          bucket={model.bucket}
          totalBucket={model.totalBucket}
          bucketSize={bucketSize}
          comparedHostnames={comparedHostnames}
          includeOther={includeOther}
        />
      )}
      position="top"
      withArrow
      openDelay={100}
      events={BUCKET_TOOLTIP_EVENTS}
      color="dark.8"
      styles={{ tooltip: { border: '1px solid var(--mantine-color-dark-4)' } }}
    >
      <Box
        ref={(node) => registerBucket(index, node)}
        data-timeline-bucket={index}
        role="button"
        tabIndex={tabbable ? 0 : -1}
        aria-label={model.ariaLabel}
        onFocus={() => onFocusBucket(index)}
        onKeyDown={(event) => onBucketKeyDown(event, index)}
        style={{
          width,
          flexShrink: 0,
          height: '100%',
          position: 'relative',
          opacity: selected ? 1 : dimmed ? 0.3 : 0.8,
          transition: dragging ? 'none' : 'opacity 0.15s',
        }}
      >
        <Box
          aria-hidden="true"
          style={{
            position: 'absolute',
            left: 0,
            right: 0,
            bottom: 0,
            height: model.baselineHeight,
            minHeight: model.baselineMinHeight,
            background: 'var(--mantine-color-dark-3)',
            opacity: model.baselineOpacity,
            borderRadius: '2px 2px 0 0',
          }}
        />
        <Box
          style={{
            position: 'absolute',
            left: 0,
            right: 0,
            bottom: 0,
            height: model.height,
            minHeight: model.minHeight,
            background: model.color,
            borderRadius: '2px 2px 0 0',
            outline: selected ? SELECTED_BAR_OUTLINE : 'none',
            overflow: 'hidden',
          }}
        >
          {model.hostStrip.length > 0 ? (
            <Box
              aria-hidden="true"
              style={{
                position: 'absolute',
                left: 0,
                right: 0,
                bottom: 0,
                height: HOST_BREAKDOWN_HEIGHT,
                display: 'flex',
              }}
            >
              {model.hostStrip.map((entry) => (
                <Box key={entry.key} style={{ flex: entry.count, background: entry.color }} />
              ))}
            </Box>
          ) : null}
        </Box>
      </Box>
    </Tooltip>
  );
});
