import { Box, Paper, Text } from '@mantine/core';
import { formatCount } from '../utils/format';

// A labelled figure with an optional detail line, as the import summary, the
// Receiver panel, its seal review and the Operations view show them.
//
// The value is set in the interface font with tabular figures, which the
// page sets for all text: a figure is read as a number, not character by
// character.
//
// A tile is framed. In a dense grid its value and detail stay on one line
// each and show their full text on hover; `wrap` lets them take more lines.
// Without a frame, the figure sits in its section and its lines wrap.
export function Metric({
  label,
  value,
  detail,
  detailColor = 'dimmed',
  valueColor,
  size = 'md',
  bg = 'dark.8',
  framed = true,
  wrap = false,
}: {
  label: string;
  // A number is shown as a count.
  value: number | string;
  detail?: string;
  detailColor?: string;
  valueColor?: string;
  size?: 'sm' | 'md' | 'lg' | 'xl';
  bg?: string;
  framed?: boolean;
  wrap?: boolean;
}) {
  const text = typeof value === 'number' ? formatCount(value) : value;
  const truncate = framed && !wrap;
  const lines = (
    <>
      <Text size="xs" c="dimmed">{label}</Text>
      <Text
        size={size}
        fw={650}
        c={valueColor}
        mt={2}
        truncate={truncate}
        title={truncate ? text : undefined}
      >
        {text}
      </Text>
      {detail ? (
        <Text size="xs" c={detailColor} mt={3} truncate={truncate} title={truncate ? detail : undefined}>
          {detail}
        </Text>
      ) : null}
    </>
  );
  if (!framed) return <Box>{lines}</Box>;
  // The largest figures get more room.
  return (
    <Paper p={size === 'xl' ? 'md' : 'sm'} bg={bg} withBorder mih={82}>
      {lines}
    </Paper>
  );
}
