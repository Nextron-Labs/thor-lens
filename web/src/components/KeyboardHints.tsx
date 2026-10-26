import { useEffect, useRef } from 'react';
import { ActionIcon, Box, Group, Kbd, Text, Tooltip } from '@mantine/core';
import { useLocalStorage } from '@mantine/hooks';
import { IconKeyboard, IconX } from '@tabler/icons-react';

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
  const [collapsed, setCollapsed] = useLocalStorage({
    key: 'thor-lens:keyboard-hints-collapsed:v1',
    defaultValue: false,
  });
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

  if (!visible) return null;

  if (collapsed) {
    return (
      <Tooltip label="Show keyboard shortcuts" withArrow>
        <ActionIcon
          pos="fixed"
          bottom={8}
          right={8}
          size="lg"
          variant="light"
          color="gray"
          onClick={() => setCollapsed(false)}
          aria-label="Show keyboard shortcuts"
          style={{ zIndex: 200 }}
        >
          <IconKeyboard size={18} />
        </ActionIcon>
      </Tooltip>
    );
  }

  return (
    <Box
      pos="fixed"
      bottom={8}
      right={8}
      px="sm"
      py="xs"
      style={{
        zIndex: 200,
        background: 'var(--mantine-color-dark-7)',
        border: '1px solid var(--mantine-color-dark-5)',
        borderRadius: 'var(--mantine-radius-sm)',
      }}
    >
      <Group gap="md" wrap="nowrap">
        <Group gap={4}>
          <Kbd size="xs">↑</Kbd>
          <Text size="xs" c="dimmed">/</Text>
          <Kbd size="xs">↓</Kbd>
          <Text size="xs" c="dimmed">nav</Text>
        </Group>
        <Group gap={4}>
          <Kbd size="xs">b</Kbd>
          <Text size="xs" c="dimmed">bookmark</Text>
        </Group>
        <Group gap={4}>
          <Kbd size="xs">t</Kbd>
          <Text size="xs" c="dimmed">tag</Text>
        </Group>
        <Group gap={4}>
          <Kbd size="xs">f</Kbd>
          <Text size="xs" c="dimmed">exclude</Text>
        </Group>
        <Group gap={4}>
          <Kbd size="xs">p</Kbd>
          <Text size="xs" c="dimmed">excl. path</Text>
        </Group>
        <Group gap={4}>
          <Kbd size="xs">d</Kbd>
          <Text size="xs" c="dimmed">deselect</Text>
        </Group>
        <Group gap={4}>
          <Kbd size="xs">c</Kbd>
          <Text size="xs" c="dimmed">clear search</Text>
        </Group>
        <Group gap={4}>
          <Kbd size="xs">/</Kbd>
          <Text size="xs" c="dimmed">search</Text>
        </Group>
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
