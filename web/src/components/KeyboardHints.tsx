import { Fragment, useEffect, useRef } from 'react';
import { ActionIcon, Box, Group, Kbd, Text, Tooltip } from '@mantine/core';
import { useLocalStorage, useMediaQuery } from '@mantine/hooks';
import { IconKeyboard, IconX } from '@tabler/icons-react';
import { SHORTCUTS, shortcutKeyLabel } from '../hooks/shortcuts';
import { tourAnchor } from '../tour/tours';

// One hint per shortcut that has one; neighbours with the same label, the
// previous and the next event, share it.
const HINTS = SHORTCUTS.reduce<Array<{ keys: string[]; label: string }>>((hints, { hint }) => {
  if (!hint) return hints;
  const previous = hints[hints.length - 1];
  if (previous?.label === hint.label) previous.keys.push(hint.key);
  else hints.push({ keys: [hint.key], label: hint.label });
  return hints;
}, []);

interface KeyboardHintsProps {
  visible?: boolean;
}

export function KeyboardHints({ visible = true }: KeyboardHintsProps) {
  // Read the stored count on the first render: the effect below adds this
  // visit to it, and until its own effect has read storage useLocalStorage
  // serves the default.
  const [visitCount, setVisitCount] = useLocalStorage({
    key: 'thor-lens:keyboard-hint-visits:v1',
    defaultValue: 0,
    getInitialValueInEffect: false,
  });
  // Read the collapsed flag on the first render too, so that collapsed hints
  // do not show expanded until the effect has run.
  const [collapsed, setCollapsed] = useLocalStorage({
    key: 'thor-lens:keyboard-hints-collapsed:v1',
    defaultValue: false,
    getInitialValueInEffect: false,
  });
  // A finger has no keys to press: on touch screens the hints would only
  // cover the event list.
  const coarsePointer = useMediaQuery('(pointer: coarse)', false, { getInitialValueInEffect: false });
  const countedVisit = useRef(false);

  useEffect(() => {
    if (countedVisit.current) return;
    countedVisit.current = true;
    const sessionKey = 'thor-lens:keyboard-hints-session-counted:v1';
    try {
      if (window.sessionStorage.getItem(sessionKey)) return;
      window.sessionStorage.setItem(sessionKey, 'true');
    } catch {
      // Blocked or full storage throws (even on access). Without it every
      // mount would count as a visit: count none.
      return;
    }
    const nextVisitCount = visitCount + 1;
    setVisitCount(nextVisitCount);
    if (nextVisitCount >= 3) {
      setCollapsed(true);
    }
  }, [setCollapsed, setVisitCount, visitCount]);

  if (!visible || coarsePointer) return null;

  if (collapsed) {
    return (
      <Tooltip label="Show keyboard shortcuts" withArrow>
        <ActionIcon
          pos="fixed"
          bottom={32}
          right={8}
          size="lg"
          variant="light"
          color="gray"
          onClick={() => setCollapsed(false)}
          aria-label="Show keyboard shortcuts"
          style={{ zIndex: 200 }}
          {...tourAnchor('timeline-shortcuts')}
        >
          <IconKeyboard size={18} />
        </ActionIcon>
      </Tooltip>
    );
  }

  return (
    <Box
      pos="fixed"
      bottom={32}
      right={8}
      px="sm"
      py="xs"
      {...tourAnchor('timeline-shortcuts')}
      style={{
        zIndex: 200,
        // A narrow window wraps the hints instead of pushing them off screen.
        maxWidth: 'calc(100vw - 16px)',
        background: 'var(--mantine-color-dark-6)',
        border: '1px solid var(--mantine-color-dark-4)',
        borderRadius: 'var(--mantine-radius-sm)',
      }}
    >
      <Group gap="md" wrap="wrap">
        {HINTS.map(({ keys, label }) => (
          <Group key={label} gap={4}>
            {keys.map((key, index) => (
              <Fragment key={key}>
                {index > 0 ? <Text size="xs" c="dimmed">/</Text> : null}
                <Kbd size="xs">{shortcutKeyLabel(key)}</Kbd>
              </Fragment>
            ))}
            <Text size="xs" c="dimmed">{label}</Text>
          </Group>
        ))}
        <Tooltip label="Collapse keyboard shortcuts" withArrow>
          <ActionIcon
            size="xs"
            variant="subtle"
            color="gray"
            onClick={() => setCollapsed(true)}
            aria-label="Collapse keyboard shortcuts"
          >
            <IconX size={12} />
          </ActionIcon>
        </Tooltip>
      </Group>
    </Box>
  );
}
