import { Paper, Text } from '@mantine/core';

// A summary tile of the Receiver panel and its seal review.
export function Metric({
  label,
  value,
  detail,
  detailColor = 'dimmed',
}: {
  label: string;
  value: string;
  detail?: string;
  detailColor?: string;
}) {
  return (
    <Paper p="sm" bg="dark.8" withBorder mih={82}>
      <Text size="xs" c="dimmed">{label}</Text>
      <Text size="md" fw={700} ff="monospace" mt={2} truncate title={value}>{value}</Text>
      {detail ? (
        <Text size="xs" c={detailColor} mt={3} truncate title={detail}>{detail}</Text>
      ) : null}
    </Paper>
  );
}
