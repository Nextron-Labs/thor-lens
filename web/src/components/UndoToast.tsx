import { useEffect, useRef } from 'react';
import { Box, Button, CloseButton, Group, Text } from '@mantine/core';

interface UndoToastProps {
  id: number;
  message: string;
  // Absent when the notice reports a write that failed: it is an alert, has
  // no Undo and stays until it is dismissed or replaced.
  onUndo?: () => void | Promise<void>;
  onDismiss: () => void;
}

export function UndoToast({ id, message, onUndo, onDismiss }: UndoToastProps) {
  const failure = !onUndo;
  // Callers pass a new onDismiss on every render, and App re-renders at least
  // every 5 s, so the timer must not depend on it or it restarts before it fires.
  const dismissRef = useRef(onDismiss);
  useEffect(() => {
    dismissRef.current = onDismiss;
  }, [onDismiss]);

  useEffect(() => {
    if (failure) return undefined;
    const timeout = window.setTimeout(() => dismissRef.current(), 6000);
    return () => window.clearTimeout(timeout);
  }, [id, failure]);

  return (
    <Box
      role={failure ? 'alert' : 'status'}
      aria-live={failure ? undefined : 'polite'}
      pos="fixed"
      bottom={40}
      left="50%"
      px="md"
      py="sm"
      style={{
        zIndex: 500,
        transform: 'translateX(-50%)',
        width: 'max-content',
        maxWidth: 'min(720px, calc(100vw - 32px))',
        background: 'var(--mantine-color-dark-5)',
        border: failure
          ? '1px solid var(--mantine-color-forensicRed-7)'
          : '1px solid var(--mantine-color-dark-3)',
        borderRadius: 'var(--mantine-radius-md)',
        boxShadow: 'var(--mantine-shadow-lg)',
      }}
    >
      <Group gap="md" wrap="nowrap">
        {/* A failure's reason and a pivot's description can be long. */}
        <Text size="sm">{message}</Text>
        {onUndo ? (
          <Button
            size="compact-sm"
            variant="light"
            color="forensicBlue"
            style={{ flexShrink: 0 }}
            onClick={() => {
              // The caller reports an undo that fails (App's showUndo).
              void onUndo();
              onDismiss();
            }}
          >
            Undo
          </Button>
        ) : null}
        <CloseButton size="sm" aria-label="Dismiss notification" onClick={onDismiss} />
      </Group>
    </Box>
  );
}
