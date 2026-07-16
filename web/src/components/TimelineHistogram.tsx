import { useMemo, useState, useRef, useEffect, useCallback } from 'react';
import { Box, Group, Button, Tooltip, Text, Stack, Select, SegmentedControl } from '@mantine/core';
import { DateTimePicker } from '@mantine/dates';
import { IconRefresh, IconFlame, IconChartBar, IconX } from '@tabler/icons-react';
import type { TimeBucket, ScoreBucket } from '../api/types';
import type { BucketSizeOption, HistogramMode, BrushSelection } from '../hooks/useAppState';
import { getObjectTypeColor } from '../theme';

interface TimelineHistogramProps {
  buckets: TimeBucket[];
  scoreBuckets: ScoreBucket[];
  bucketSize: string;
  bucketSizeOverride: BucketSizeOption;
  onBucketSizeChange: (size: BucketSizeOption) => void;
  histogramMode: HistogramMode;
  onHistogramModeChange: (mode: HistogramMode) => void;
  from: string | null;
  to: string | null;
  onDateRangeChange: (from: string | null, to: string | null) => void;
  brushSelection: BrushSelection | null;
  onBrushSelectionChange: (selection: BrushSelection | null) => void;
  onReset: () => void;
}

// Get color for score value
// INFO (< 40) = green, NOTICE (40-59) = blue
function getScoreBarColor(score: number, maxScore: number): string {
  const intensity = score / maxScore;
  // Use absolute score thresholds for consistency with other components
  if (score < 40) return 'var(--mantine-color-forensicGreen-5)';  // INFO level
  if (score < 60) return 'var(--mantine-color-forensicBlue-5)';   // NOTICE level
  if (intensity < 0.7) return 'var(--mantine-color-forensicYellow-5)';
  if (intensity < 0.85) return 'var(--mantine-color-forensicYellow-7)';
  return 'var(--mantine-color-forensicRed-5)';
}

const BUCKET_SIZE_OPTIONS = [
  { value: 'auto', label: 'Auto' },
  { value: 'minute', label: 'Minutes' },
  { value: 'hour', label: 'Hours' },
  { value: 'day', label: 'Days' },
  { value: 'week', label: 'Weeks' },
  { value: 'month', label: 'Months' },
];

function formatBucketLabel(bucket: string, bucketSize: string): string {
  try {
    const d = new Date(bucket);
    switch (bucketSize) {
      case 'minute':
        return d.toLocaleString();
      case 'hour':
        return `${d.toLocaleDateString()} ${d.getHours()}:00`;
      case 'week':
        return `Week of ${d.toLocaleDateString()}`;
      case 'month':
        return d.toLocaleDateString('en-US', { year: 'numeric', month: 'long' });
      default:
        return d.toLocaleDateString();
    }
  } catch {
    return bucket;
  }
}

function formatLocalDateTime(d: Date): string {
  const year = d.getFullYear();
  const month = String(d.getMonth() + 1).padStart(2, '0');
  const day = String(d.getDate()).padStart(2, '0');
  const hours = String(d.getHours()).padStart(2, '0');
  const minutes = String(d.getMinutes()).padStart(2, '0');
  const seconds = String(d.getSeconds()).padStart(2, '0');
  return `${year}-${month}-${day}T${hours}:${minutes}:${seconds}`;
}

export function TimelineHistogram({
  buckets,
  scoreBuckets,
  bucketSize,
  bucketSizeOverride,
  onBucketSizeChange,
  histogramMode,
  onHistogramModeChange,
  from,
  to,
  onDateRangeChange,
  brushSelection,
  onBrushSelectionChange,
  onReset,
}: TimelineHistogramProps) {
  const [histogramHeight, setHistogramHeight] = useState(60);
  const [isResizing, setIsResizing] = useState(false);
  const [containerWidth, setContainerWidth] = useState(800);
  const histogramContainerRef = useRef<HTMLDivElement>(null);
  
  // Brush selection state
  const [isDragging, setIsDragging] = useState(false);
  const [dragStartIndex, setDragStartIndex] = useState<number | null>(null);
  const [dragEndIndex, setDragEndIndex] = useState<number | null>(null);
  
  // Hover state for cursor tooltip
  const [hoverIndex, setHoverIndex] = useState<number | null>(null);
  const [hoverX, setHoverX] = useState<number>(0);

  // Track container width for responsive bar sizing
  useEffect(() => {
    const container = histogramContainerRef.current;
    if (!container) return;

    const resizeObserver = new ResizeObserver((entries) => {
      for (const entry of entries) {
        setContainerWidth(entry.contentRect.width);
      }
    });

    resizeObserver.observe(container);
    return () => resizeObserver.disconnect();
  }, []);

  const maxCount = useMemo(
    () => Math.max(...buckets.map(b => b.total || 0), 1),
    [buckets]
  );

  const maxScore = useMemo(
    () => Math.max(...scoreBuckets.map(b => b.max_score || 0), 1),
    [scoreBuckets]
  );

  const maxScoreBucketCount = useMemo(
    () => Math.max(...scoreBuckets.map(b => b.count || 0), 1),
    [scoreBuckets]
  );

  // Current buckets and bar count based on mode
  const currentBuckets = histogramMode === 'count' ? buckets : scoreBuckets;

  const fromDate = useMemo(() => (from ? new Date(from) : null), [from]);
  const toDate = useMemo(() => (to ? new Date(to) : null), [to]);

  const handleFromChange = (date: Date | null) => {
    const newFrom = date ? formatLocalDateTime(date) : null;
    onDateRangeChange(newFrom, to);
  };

  const handleToChange = (date: Date | null) => {
    const newTo = date ? formatLocalDateTime(date) : null;
    onDateRangeChange(from, newTo);
  };

  const handleResizeStart = (e: React.MouseEvent) => {
    e.preventDefault();
    const startY = e.clientY;
    const startHeight = histogramHeight;

    const handleMove = (moveEvent: MouseEvent) => {
      const delta = moveEvent.clientY - startY;
      setHistogramHeight(Math.max(40, Math.min(300, startHeight + delta)));
    };

    const handleUp = () => {
      setIsResizing(false);
      document.removeEventListener('mousemove', handleMove);
      document.removeEventListener('mouseup', handleUp);
    };

    setIsResizing(true);
    document.addEventListener('mousemove', handleMove);
    document.addEventListener('mouseup', handleUp);
  };

  // Quick date presets
  const setLast2Days = () => {
    const now = new Date();
    const end = new Date(now.getFullYear(), now.getMonth(), now.getDate(), 23, 59, 59);
    const start = new Date(end);
    start.setDate(start.getDate() - 2);
    start.setHours(0, 0, 0, 0);
    onDateRangeChange(formatLocalDateTime(start), formatLocalDateTime(end));
  };

  const setLast7Days = () => {
    const now = new Date();
    const end = new Date(now.getFullYear(), now.getMonth(), now.getDate(), 23, 59, 59);
    const start = new Date(end);
    start.setDate(start.getDate() - 7);
    start.setHours(0, 0, 0, 0);
    onDateRangeChange(formatLocalDateTime(start), formatLocalDateTime(end));
  };

  const setLast30Days = () => {
    const now = new Date();
    const end = new Date(now.getFullYear(), now.getMonth(), now.getDate(), 23, 59, 59);
    const start = new Date(end);
    start.setDate(start.getDate() - 30);
    start.setHours(0, 0, 0, 0);
    onDateRangeChange(formatLocalDateTime(start), formatLocalDateTime(end));
  };

  const setLast3Months = () => {
    const now = new Date();
    const end = new Date(now.getFullYear(), now.getMonth(), now.getDate(), 23, 59, 59);
    const start = new Date(end);
    start.setMonth(start.getMonth() - 3);
    start.setHours(0, 0, 0, 0);
    onDateRangeChange(formatLocalDateTime(start), formatLocalDateTime(end));
  };

  // Calculate bar width based on bucket count and container width
  // Bars should scale proportionally with available space
  const barWidth = useMemo(() => {
    const count = currentBuckets.length;
    if (count === 0) return 16;
    
    // Available width minus gaps (1px per gap)
    const availableWidth = containerWidth - 8; // 8px padding
    const gaps = count - 1;
    const widthPerBar = (availableWidth - gaps) / count;
    
    // Clamp between 2px and 24px
    return Math.max(2, Math.min(24, widthPerBar));
  }, [currentBuckets.length, containerWidth]);

  // Get bucket end time based on bucket size
  const getBucketEndTime = useCallback((bucketTime: string): string => {
    const date = new Date(bucketTime);
    switch (bucketSize) {
      case 'minute':
        date.setMinutes(date.getMinutes() + 1);
        break;
      case 'hour':
        date.setHours(date.getHours() + 1);
        break;
      case 'week':
        date.setDate(date.getDate() + 7);
        break;
      case 'month':
        date.setMonth(date.getMonth() + 1);
        break;
      default: // day
        date.setDate(date.getDate() + 1);
    }
    return formatLocalDateTime(date);
  }, [bucketSize]);

  // Calculate bucket index from mouse X position in the histogram container
  const getBucketIndexFromMouseX = useCallback((e: React.MouseEvent) => {
    const container = histogramContainerRef.current;
    if (!container || currentBuckets.length === 0) return 0;
    
    const rect = container.getBoundingClientRect();
    const padding = 4; // matches the container padding
    const x = e.clientX - rect.left - padding;
    const availableWidth = rect.width - padding * 2;
    
    // Calculate which bucket the mouse is over
    const bucketWidth = availableWidth / currentBuckets.length;
    const index = Math.floor(x / bucketWidth);
    
    // Clamp to valid range
    return Math.max(0, Math.min(currentBuckets.length - 1, index));
  }, [currentBuckets.length]);

  // Handle brush selection mouse events - now works on container level
  const handleContainerMouseDown = useCallback((e: React.MouseEvent) => {
    // Only start brush on left mouse button
    if (e.button !== 0) return;
    e.preventDefault();
    
    const index = getBucketIndexFromMouseX(e);
    setIsDragging(true);
    setDragStartIndex(index);
    setDragEndIndex(index);
  }, [getBucketIndexFromMouseX]);

  const handleContainerMouseMove = useCallback((e: React.MouseEvent) => {
    const index = getBucketIndexFromMouseX(e);
    const container = histogramContainerRef.current;
    
    if (container) {
      const rect = container.getBoundingClientRect();
      setHoverX(e.clientX - rect.left);
    }
    setHoverIndex(index);
    
    if (isDragging) {
      setDragEndIndex(index);
    }
  }, [isDragging, getBucketIndexFromMouseX]);

  const handleContainerMouseLeave = useCallback(() => {
    setHoverIndex(null);
  }, []);

  const getSelectionTimes = useCallback((startIdx: number, endIdx: number) => {
    const startBucket = currentBuckets[startIdx];
    const endBucket = currentBuckets[endIdx];
    if (!startBucket || !endBucket) {
      return null;
    }

    const fromTime = formatLocalDateTime(new Date(startBucket.bucket));
    let toTime = getBucketEndTime(endBucket.bucket);

    if (startIdx === endIdx) {
      const nextBucket = currentBuckets[endIdx + 1];
      if (nextBucket) {
        toTime = formatLocalDateTime(new Date(nextBucket.bucket));
      }
    }

    return { from: fromTime, to: toTime };
  }, [currentBuckets, getBucketEndTime]);

  const handleBrushEnd = useCallback(() => {
    if (isDragging && dragStartIndex !== null && dragEndIndex !== null) {
      const startIdx = Math.min(dragStartIndex, dragEndIndex);
      const endIdx = Math.max(dragStartIndex, dragEndIndex);

      const selection = getSelectionTimes(startIdx, endIdx);
      if (selection) {
        onBrushSelectionChange(selection);
      }
    }
    
    setIsDragging(false);
    setDragStartIndex(null);
    setDragEndIndex(null);
  }, [isDragging, dragStartIndex, dragEndIndex, getSelectionTimes, onBrushSelectionChange]);

  // Clear selection on double-click
  const handleDoubleClick = useCallback(() => {
    onBrushSelectionChange(null);
  }, [onBrushSelectionChange]);

  // Calculate which buckets are selected
  const getSelectionRange = useCallback(() => {
    // If actively dragging, use drag indices
    if (isDragging && dragStartIndex !== null && dragEndIndex !== null) {
      return {
        startIdx: Math.min(dragStartIndex, dragEndIndex),
        endIdx: Math.max(dragStartIndex, dragEndIndex),
      };
    }
    
    // If we have a brush selection, find matching bucket indices
    if (brushSelection && currentBuckets.length > 0) {
      const brushFrom = new Date(brushSelection.from).getTime();
      const brushTo = new Date(brushSelection.to).getTime();
      
      let startIdx = -1;
      let endIdx = -1;
      
      for (let i = 0; i < currentBuckets.length; i++) {
        const bucketTime = new Date(currentBuckets[i].bucket).getTime();
        const bucketEnd = new Date(getBucketEndTime(currentBuckets[i].bucket)).getTime();
        
        if (startIdx === -1 && bucketEnd > brushFrom) {
          startIdx = i;
        }
        if (bucketTime < brushTo) {
          endIdx = i;
        }
      }
      
      if (startIdx !== -1 && endIdx !== -1) {
        return { startIdx, endIdx };
      }
    }
    
    return null;
  }, [isDragging, dragStartIndex, dragEndIndex, brushSelection, currentBuckets, getBucketEndTime]);

  const selectionRange = getSelectionRange();

  // Format duration for display
  const formatDuration = useCallback((fromStr: string, toStr: string): string => {
    const fromDate = new Date(fromStr);
    const toDate = new Date(toStr);
    const diffMs = toDate.getTime() - fromDate.getTime();
    
    const minutes = Math.floor(diffMs / 60000);
    const hours = Math.floor(minutes / 60);
    const days = Math.floor(hours / 24);
    
    if (days > 0) {
      return days === 1 ? '1 day' : `${days} days`;
    }
    if (hours > 0) {
      return hours === 1 ? '1 hour' : `${hours} hours`;
    }
    return minutes <= 1 ? '1 minute' : `${minutes} minutes`;
  }, []);

  // Get current brush selection times (from drag or committed selection)
  const getCurrentSelectionTimes = useCallback(() => {
    if (isDragging && dragStartIndex !== null && dragEndIndex !== null) {
      const startIdx = Math.min(dragStartIndex, dragEndIndex);
      const endIdx = Math.max(dragStartIndex, dragEndIndex);
      const selection = getSelectionTimes(startIdx, endIdx);
      if (selection) {
        return selection;
      }
    }
    return brushSelection;
  }, [isDragging, dragStartIndex, dragEndIndex, getSelectionTimes, brushSelection]);

  const currentSelection = getCurrentSelectionTimes();

  // Add global mouse up listener to handle drag ending outside component
  useEffect(() => {
    const handleGlobalMouseUp = () => {
      if (isDragging) {
        handleBrushEnd();
      }
    };

    document.addEventListener('mouseup', handleGlobalMouseUp);
    return () => document.removeEventListener('mouseup', handleGlobalMouseUp);
  }, [isDragging, handleBrushEnd]);

  return (
    <Box
      px="md"
      py="xs"
      style={{
        background: 'var(--mantine-color-dark-7)',
        borderBottom: '1px solid var(--mantine-color-dark-5)',
      }}
    >
      {/* Histogram with brush selection */}
      <Box
        ref={histogramContainerRef}
        onMouseDown={handleContainerMouseDown}
        onMouseMove={handleContainerMouseMove}
        onMouseLeave={handleContainerMouseLeave}
        onDoubleClick={handleDoubleClick}
        style={{
          height: histogramHeight,
          background: 'var(--mantine-color-dark-6)',
          borderRadius: 'var(--mantine-radius-sm)',
          display: 'flex',
          alignItems: 'flex-end',
          justifyContent: 'center',
          gap: 1,
          padding: 4,
          overflow: 'hidden',
          position: 'relative',
          cursor: isDragging ? 'col-resize' : 'crosshair',
          userSelect: 'none',
        }}
      >
        {currentBuckets.length === 0 ? (
          <Text size="xs" c="dimmed">No data for selected range</Text>
        ) : histogramMode === 'count' ? (
          // Count mode: stacked bars by type
          buckets.map((bucket, i) => {
            const isInSelection = selectionRange && i >= selectionRange.startIdx && i <= selectionRange.endIdx;
            const hasSelection = selectionRange !== null || brushSelection !== null;
            
            return (
              <Tooltip
                key={i}
                label={`${formatBucketLabel(bucket.bucket, bucketSize)}: ${bucket.total} events`}
                position="top"
                withArrow
              >
                <Box
                  style={{
                    width: barWidth,
                    flexShrink: 0,
                    height: `${(bucket.total / maxCount) * 100}%`,
                    minHeight: 4,
                    display: 'flex',
                    flexDirection: 'column-reverse',
                    borderRadius: '2px 2px 0 0',
                    pointerEvents: 'none', // Let container handle mouse events
                    opacity: hasSelection ? (isInSelection ? 1 : 0.3) : 0.8,
                    transition: isDragging ? 'none' : 'opacity 0.15s',
                    outline: isInSelection ? '1px solid var(--mantine-color-forensicBlue-5)' : 'none',
                  }}
                >
                  {Object.entries(bucket.type_counts || {}).map(([type, count]) => (
                    <Box
                      key={type}
                      style={{
                        width: '100%',
                        height: `${(count / bucket.total) * 100}%`,
                        background: getObjectTypeColor(type),
                      }}
                    />
                  ))}
                </Box>
              </Tooltip>
            );
          })
        ) : (
          // Score mode: event density controls height; max score controls color.
          // This keeps score-zero evidence visible instead of collapsing it to the baseline.
          scoreBuckets.map((bucket, i) => {
            const isInSelection = selectionRange && i >= selectionRange.startIdx && i <= selectionRange.endIdx;
            const hasSelection = selectionRange !== null || brushSelection !== null;
            const scoreDescription = bucket.max_score > 0
              ? `max score ${Math.round(bucket.max_score)}`
              : 'no positive score';
            
            return (
              <Tooltip
                key={i}
                label={`${formatBucketLabel(bucket.bucket, bucketSize)}: ${bucket.count} events, ${scoreDescription}`}
                position="top"
                withArrow
              >
                <Box
                  style={{
                    width: barWidth,
                    flexShrink: 0,
                    height: `${(bucket.count / maxScoreBucketCount) * 100}%`,
                    minHeight: 4,
                    background: bucket.max_score > 0 
                      ? getScoreBarColor(bucket.max_score, maxScore)
                      : 'var(--mantine-color-dark-3)',
                    borderRadius: '2px 2px 0 0',
                    pointerEvents: 'none', // Let container handle mouse events
                    opacity: hasSelection ? (isInSelection ? 1 : 0.3) : 0.8,
                    transition: isDragging ? 'none' : 'opacity 0.15s',
                    outline: isInSelection ? '1px solid var(--mantine-color-forensicBlue-5)' : 'none',
                  }}
                />
              </Tooltip>
            );
          })
        )}

        {/* Cursor date/time tooltip - follows mouse position */}
        {hoverIndex !== null && currentBuckets[hoverIndex] && !isDragging && (
          <Box
            style={{
              position: 'absolute',
              left: hoverX,
              top: -28,
              transform: 'translateX(-50%)',
              pointerEvents: 'none',
              zIndex: 20,
            }}
          >
            <Box
              style={{
                background: 'var(--mantine-color-dark-8)',
                border: '1px solid var(--mantine-color-dark-4)',
                borderRadius: 4,
                padding: '2px 8px',
                whiteSpace: 'nowrap',
              }}
            >
              <Text size="xs" ff="monospace" c="gray.3">
                {new Date(currentBuckets[hoverIndex].bucket).toLocaleString()}
              </Text>
            </Box>
            {/* Pointer arrow */}
            <Box
              style={{
                position: 'absolute',
                left: '50%',
                bottom: -6,
                transform: 'translateX(-50%)',
                width: 0,
                height: 0,
                borderLeft: '6px solid transparent',
                borderRight: '6px solid transparent',
                borderTop: '6px solid var(--mantine-color-dark-4)',
              }}
            />
          </Box>
        )}

        {/* Selection overlay with labels */}
        {currentSelection && (
          <Box
            style={{
              position: 'absolute',
              bottom: 0,
              left: 0,
              right: 0,
              pointerEvents: 'none',
            }}
          >
            {/* Selection info bar */}
            <Box
              style={{
                position: 'absolute',
                bottom: -24,
                left: '50%',
                transform: 'translateX(-50%)',
                display: 'flex',
                alignItems: 'center',
                gap: 8,
                background: 'var(--mantine-color-forensicBlue-9)',
                border: '1px solid var(--mantine-color-forensicBlue-5)',
                borderRadius: 4,
                padding: '2px 8px',
                whiteSpace: 'nowrap',
                zIndex: 10,
              }}
            >
              <Text size="xs" ff="monospace" c="forensicBlue.2">
                {new Date(currentSelection.from).toLocaleString()}
              </Text>
              <Box
                style={{
                  background: 'var(--mantine-color-forensicBlue-5)',
                  borderRadius: 4,
                  padding: '1px 6px',
                }}
              >
                <Text size="xs" fw={600} c="white">
                  {formatDuration(currentSelection.from, currentSelection.to)}
                </Text>
              </Box>
              <Text size="xs" ff="monospace" c="forensicBlue.2">
                {new Date(currentSelection.to).toLocaleString()}
              </Text>
            </Box>
          </Box>
        )}
      </Box>

      {/* Resize handle */}
      <Box
        onMouseDown={handleResizeStart}
        style={{
          height: 4,
          background: isResizing ? 'var(--mantine-color-forensicBlue-5)' : 'var(--mantine-color-dark-5)',
          cursor: 'ns-resize',
          borderRadius: 2,
          marginTop: 2,
          transition: 'background 0.2s',
        }}
        onMouseEnter={(e) => !isResizing && (e.currentTarget.style.background = 'var(--mantine-color-forensicBlue-5)')}
        onMouseLeave={(e) => !isResizing && (e.currentTarget.style.background = 'var(--mantine-color-dark-5)')}
      />

      {/* Date range pickers and controls */}
      <Group mt="xs" gap="xs" align="flex-end">
        <Stack gap={2}>
          <Text size="xs" c="dimmed">From</Text>
          <DateTimePicker
            value={fromDate}
            onChange={handleFromChange}
            placeholder="Start date"
            size="xs"
            clearable
            valueFormat="YYYY-MM-DD HH:mm"
            styles={{
              input: {
                width: 180,
                fontFamily: 'var(--mantine-font-family-monospace)',
                fontSize: 11,
              },
            }}
          />
        </Stack>

        <Stack gap={2}>
          <Text size="xs" c="dimmed">To</Text>
          <DateTimePicker
            value={toDate}
            onChange={handleToChange}
            placeholder="End date"
            size="xs"
            clearable
            valueFormat="YYYY-MM-DD HH:mm"
            styles={{
              input: {
                width: 180,
                fontFamily: 'var(--mantine-font-family-monospace)',
                fontSize: 11,
              },
            }}
          />
        </Stack>

        {/* Bucket size selector */}
        <Stack gap={2}>
          <Text size="xs" c="dimmed">Bar size</Text>
          <Select
            value={bucketSizeOverride}
            onChange={(value) => onBucketSizeChange((value || 'auto') as BucketSizeOption)}
            data={BUCKET_SIZE_OPTIONS}
            size="xs"
            styles={{
              input: {
                width: 100,
                fontSize: 11,
              },
            }}
          />
        </Stack>

        {/* Show effective bucket size when auto */}
        {bucketSizeOverride === 'auto' && (
          <Text size="xs" c="dimmed" style={{ alignSelf: 'center', paddingBottom: 6 }}>
            ({bucketSize})
          </Text>
        )}

        {/* Histogram mode toggle */}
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
                    <span>Count</span>
                  </Group>
                ), 
                value: 'count' 
              },
              { 
                label: (
                  <Group gap={4} wrap="nowrap">
                    <IconFlame size={12} />
                    <span>Score</span>
                  </Group>
                ), 
                value: 'score' 
              },
            ]}
            size="xs"
            color={histogramMode === 'score' ? 'forensicYellow' : 'forensicBlue'}
          />
        </Stack>

        {/* Clear selection button (when active) */}
        {brushSelection && (
          <Button
            variant="light"
            size="xs"
            color="forensicYellow"
            leftSection={<IconX size={14} />}
            onClick={() => onBrushSelectionChange(null)}
          >
            Clear Selection
          </Button>
        )}

        {/* Quick date presets */}
        <Group gap={4} style={{ marginLeft: 'auto' }}>
          <Button
            variant="subtle"
            size="xs"
            color="gray"
            onClick={setLast2Days}
          >
            2 days
          </Button>
          <Button
            variant="subtle"
            size="xs"
            color="gray"
            onClick={setLast7Days}
          >
            7 days
          </Button>
          <Button
            variant="subtle"
            size="xs"
            color="gray"
            onClick={setLast30Days}
          >
            30 days
          </Button>
          <Button
            variant="subtle"
            size="xs"
            color="gray"
            onClick={setLast3Months}
          >
            3 months
          </Button>
          <Button
            variant="subtle"
            size="xs"
            color="gray"
            leftSection={<IconRefresh size={14} />}
            onClick={onReset}
          >
            All
          </Button>
        </Group>
      </Group>
    </Box>
  );
}
