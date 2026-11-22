import { Box, Button, Popover, Text } from '@mantine/core';
import { IconFlame } from '@tabler/icons-react';
import { formatMinScore, getThorScoreBand, scoreBandColor } from '../utils/thorScore';
import { MinScoreSlider } from './MinScoreSlider';

// MinScoreControl is the minimum score of a toolbar: a button that says what
// is set and opens the slider the Timeline's filters have.
export function MinScoreControl({
  value,
  onChange,
  disabled,
  title = 'Keep the entries that have this score or a higher one',
}: {
  value: number;
  onChange: (value: number) => void;
  disabled?: boolean;
  title?: string;
}) {
  const active = value > 0;
  return (
    <Popover position="bottom-start" shadow="md" withArrow trapFocus returnFocus>
      <Popover.Target>
        <Button
          size="xs"
          variant={active ? 'light' : 'subtle'}
          color={active ? scoreBandColor(getThorScoreBand(value), 'token') : 'gray'}
          leftSection={<IconFlame size={14} />}
          title={title}
          aria-label={active ? `Minimum score: ${formatMinScore(value)}` : 'Minimum score: none'}
          aria-haspopup="dialog"
          disabled={disabled}
        >
          {active ? `Score ${value}+` : 'Min score'}
        </Button>
      </Popover.Target>
      <Popover.Dropdown aria-label="Minimum score">
        <Box w={250}>
          <Text size="xs" fw={600} c="dimmed" tt="uppercase" mb="xs">
            Min score
            {active ? (
              <Text span size="xs" fw={600} ml={8} tt="none" c={scoreBandColor(getThorScoreBand(value), 'token')}>
                {formatMinScore(value)}
              </Text>
            ) : null}
          </Text>
          <MinScoreSlider value={value} onChange={onChange} />
        </Box>
      </Popover.Dropdown>
    </Popover>
  );
}
