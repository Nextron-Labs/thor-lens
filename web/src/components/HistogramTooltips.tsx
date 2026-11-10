import { Box, Group, Stack, Text } from '@mantine/core';
import type { ScoreBucket, TimeBucket } from '../api/types';
import { getObjectTypeColor, NEUTRAL_HOST_COLOR } from '../theme';
import { comparedHostComposition, rankedHostCounts } from '../utils/hostBreakdown';
import { getThorScoreBand, THOR_UNSCORED_SCORE_MAX } from '../utils/thorScore';
import { formatBucketLabel } from '../utils/timelineRange';

// The details of one timeline histogram bucket, shown over its bar.

const MAX_TOOLTIP_HOSTS = 5;

function HostBreakdown({
  counts,
  comparedHostnames,
  includeOther = false,
  scoreMode = false,
}: {
  counts: Record<string, number> | undefined;
  comparedHostnames: string[];
  includeOther?: boolean;
  scoreMode?: boolean;
}) {
  const ranked = rankedHostCounts(counts);
  if (ranked.length === 0) return null;

  const total = ranked.reduce((sum, [, count]) => sum + count, 0);
  const explicitBreakdown = comparedHostnames.length > 0;
  const visible = explicitBreakdown
    ? comparedHostComposition(counts, comparedHostnames, includeOther)
    : ranked.slice(0, MAX_TOOLTIP_HOSTS).map(([hostname, count]) => ({
        key: hostname,
        label: hostname,
        count,
        color: NEUTRAL_HOST_COLOR,
      }));
  const remaining = explicitBreakdown ? 0 : ranked.length - visible.length;

  return (
    <Stack gap={3} mt={3}>
      <Text size="xs" c="gray.4">
        {scoreMode
          ? 'Timeline points by host (not score)'
          : explicitBreakdown
            ? 'Host breakdown (timeline-point share)'
            : `Hosts in bucket (${ranked.length})`}
      </Text>
      {visible.map((entry) => (
        <Group key={entry.key} gap="xs" justify="space-between" wrap="nowrap">
          <Group gap={6} wrap="nowrap" style={{ minWidth: 0 }}>
            <Box
              aria-hidden="true"
              style={{
                width: 8,
                height: 8,
                borderRadius: 2,
                background: entry.color,
                flexShrink: 0,
              }}
            />
            <Text size="xs" c="gray.2" ff="monospace" truncate>{entry.label}</Text>
          </Group>
          <Text size="xs" c="gray.3" ff="monospace">
            {entry.count.toLocaleString()} · {total > 0 ? Math.round((entry.count / total) * 100) : 0}%
          </Text>
        </Group>
      ))}
      {remaining > 0 ? (
        <Text size="xs" c="gray.5">+{remaining} other {remaining === 1 ? 'host' : 'hosts'}</Text>
      ) : null}
    </Stack>
  );
}

export function CountBucketTooltip({
  bucket,
  totalBucket,
  bucketSize,
  comparedHostnames,
  includeOther,
}: {
  bucket: TimeBucket;
  totalBucket: TimeBucket;
  bucketSize: string;
  comparedHostnames: string[];
  includeOther: boolean;
}) {
  const typeCounts = Object.entries(bucket.type_counts || {})
    .sort(([, left], [, right]) => right - left);
  const visibleTypes = typeCounts.slice(0, 5);
  const remainingTypes = typeCounts.length - visibleTypes.length;

  return (
    <Stack gap={4} miw={190}>
      <Text size="xs" fw={600} c="gray.0">
        {formatBucketLabel(bucket.bucket, bucketSize)}
      </Text>
      <Text size="xs" c="gray.3">
        {totalBucket.total !== bucket.total
          ? `${bucket.total.toLocaleString()} selected / ${totalBucket.total.toLocaleString()} total`
          : `${bucket.total.toLocaleString()} timeline point${bucket.total === 1 ? '' : 's'}`}
      </Text>
      <Group gap="md" justify="space-between" wrap="nowrap">
        <Text size="xs" c="gray.3">Highest score</Text>
        <Text size="xs" c="gray.1" ff="monospace">
          {Math.round(bucket.max_score || 0)}
        </Text>
      </Group>
      {visibleTypes.map(([type, count]) => (
        <Group key={type} gap="xs" justify="space-between" wrap="nowrap">
          <Group gap={6} wrap="nowrap" style={{ minWidth: 0 }}>
            <Box
              style={{
                width: 8,
                height: 8,
                flexShrink: 0,
                borderRadius: 2,
                background: getObjectTypeColor(type),
              }}
            />
            <Text size="xs" c="gray.2" truncate>
              {type}
            </Text>
          </Group>
          <Text size="xs" c="gray.3" ff="monospace">
            {count.toLocaleString()}
          </Text>
        </Group>
      ))}
      {remainingTypes > 0 && (
        <Text size="xs" c="gray.5">
          +{remainingTypes} more object type{remainingTypes === 1 ? '' : 's'}
        </Text>
      )}
      <HostBreakdown
        counts={bucket.hostname_counts}
        comparedHostnames={comparedHostnames}
        includeOther={includeOther}
      />
    </Stack>
  );
}

export function ScoreBucketTooltip({
  bucket,
  totalBucket,
  bucketSize,
  comparedHostnames,
  includeOther,
}: {
  bucket: ScoreBucket;
  totalBucket: ScoreBucket;
  bucketSize: string;
  comparedHostnames: string[];
  includeOther: boolean;
}) {
  return (
    <Stack gap={4} miw={170}>
      <Text size="xs" fw={600} c="gray.0">
        {formatBucketLabel(bucket.bucket, bucketSize)}
      </Text>
      <Group gap="md" justify="space-between" wrap="nowrap">
        <Text size="xs" c="gray.3">{totalBucket.count !== bucket.count ? 'Selected / total' : 'Timeline points'}</Text>
        <Text size="xs" c="gray.1" ff="monospace">
          {totalBucket.count !== bucket.count
            ? `${bucket.count.toLocaleString()} / ${totalBucket.count.toLocaleString()}`
            : bucket.count.toLocaleString()}
        </Text>
      </Group>
      <Group gap="md" justify="space-between" wrap="nowrap">
        <Text size="xs" c="gray.3">Score sum</Text>
        <Text size="xs" c="gray.1" ff="monospace">
          {Math.round(bucket.sum_score).toLocaleString()}
        </Text>
      </Group>
      <Group gap="md" justify="space-between" wrap="nowrap">
        <Text size="xs" c="gray.3">Highest score</Text>
        <Text size="xs" c="gray.1" ff="monospace">
          {Math.round(bucket.max_score)}
        </Text>
      </Group>
      {getThorScoreBand(bucket.max_score) === 'unscored' && (
        <Text size="xs" c="gray.5">No score above {THOR_UNSCORED_SCORE_MAX} in this bucket</Text>
      )}
      <HostBreakdown
        counts={bucket.hostname_counts}
        comparedHostnames={comparedHostnames}
        includeOther={includeOther}
        scoreMode
      />
    </Stack>
  );
}
