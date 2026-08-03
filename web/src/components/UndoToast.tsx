import { useEffect } from 'react';
import { Box, Button, Group, Text } from '@mantine/core';

interface UndoToastProps {
  id: number;
  message: string;
  onUndo: () => void | Promise<void>;
  onDismiss: () => void;
}

export function UndoToast({ id, message, onUndo, onDismiss }: UndoToastProps) {
  useEffect(() => {
    const timeout = window.setTimeout(onDismiss, 6000);
    return () => window.clearTimeout(timeout);
  }, [id, onDismiss]);

  return (
    <Box
      role="status"
      aria-live="polite"
      pos="fixed"
      bottom={16}
      left="50%"
      px="md"
      py="sm"
      style={{
        zIndex: 500,
        transform: 'translateX(-50%)',
        background: 'var(--mantine-color-dark-5)',
        border: '1px solid var(--mantine-color-dark-3)',
        borderRadius: 'var(--mantine-radius-md)',
        boxShadow: 'var(--mantine-shadow-lg)',
      }}
    >
      <Group gap="md" wrap="nowrap">
        <Text size="sm" style={{ whiteSpace: 'nowrap' }}>{message}</Text>
        <Button
          size="compact-sm"
          variant="light"
          color="forensicBlue"
          onClick={() => {
            void onUndo();
            onDismiss();
          }}
        >
          Undo
        </Button>
      </Group>
    </Box>
  );
}
