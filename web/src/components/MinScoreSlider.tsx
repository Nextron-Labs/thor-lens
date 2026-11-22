import { useState } from 'react';
import { Box, Button, Group, Slider } from '@mantine/core';
import { getThorScoreBand, scoreBandColor, THOR_SCORE_BANDS } from '../utils/thorScore';

// One shortcut at the start of each score band.
const MIN_SCORE_SHORTCUTS = THOR_SCORE_BANDS.map(({ band, label, min }, index) => ({
  value: min,
  band,
  description: band === 'unscored'
    ? `Minimum score ${min}+: everything`
    : index === THOR_SCORE_BANDS.length - 1
      ? `Minimum score ${min}+: ${label}`
      : `Minimum score ${min}+: ${label} and above`,
}));

// MinScoreSlider chooses the lowest score to show: a slider for any score,
// and a shortcut at the start of each score band. onChange is called when a
// drag ends, not while it lasts.
export function MinScoreSlider({ value, onChange }: { value: number; onChange: (value: number) => void }) {
  const [draft, setDraft] = useState(value);
  // The value changed elsewhere: a removed filter chip, a reset.
  const [seenValue, setSeenValue] = useState(value);
  if (seenValue !== value) {
    setSeenValue(value);
    setDraft(value);
  }

  return (
    <>
      <Box px={10} mb="xs">
        {/* Step 1 and a mark at each band start, so the slider reaches
            every shortcut; any other minimum works the same. */}
        <Slider
          value={draft}
          onChange={setDraft}
          onChangeEnd={onChange}
          min={0}
          max={100}
          step={1}
          marks={[
            ...MIN_SCORE_SHORTCUTS.map(({ value: mark }) => ({ value: mark, label: String(mark) })),
            { value: 100, label: '100' },
          ]}
          size="xs"
          color={scoreBandColor(getThorScoreBand(draft), 'token')}
          thumbLabel="Minimum score"
          styles={{
            markLabel: {
              fontSize: 9,
              whiteSpace: 'nowrap',
            },
          }}
        />
      </Box>
      <Group gap={4} wrap="nowrap">
        {MIN_SCORE_SHORTCUTS.map(({ value: shortcut, band, description }) => (
          <Button
            key={shortcut}
            size="xs"
            variant={value === shortcut ? 'filled' : 'subtle'}
            color={band === 'unscored' ? 'gray' : scoreBandColor(band, 'token')}
            aria-label={description}
            aria-pressed={value === shortcut}
            title={description}
            onClick={() => {
              setDraft(shortcut);
              onChange(shortcut);
            }}
            px={6}
          >
            {shortcut}+
          </Button>
        ))}
      </Group>
    </>
  );
}
