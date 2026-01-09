import { Box, Group, Kbd, Text } from '@mantine/core';

interface KeyboardHintsProps {
  visible?: boolean;
}

export function KeyboardHints({ visible = true }: KeyboardHintsProps) {
  if (!visible) return null;
  
  return (
    <Box
      pos="fixed"
      bottom={8}
      right={8}
      px="sm"
      py="xs"
      style={{
        background: 'var(--mantine-color-dark-7)',
        border: '1px solid var(--mantine-color-dark-5)',
        borderRadius: 'var(--mantine-radius-sm)',
      }}
    >
      <Group gap="md">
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
      </Group>
    </Box>
  );
}
