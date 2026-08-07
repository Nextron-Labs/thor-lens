import { useEffect, useRef, type ReactNode } from 'react';
import { Box, Portal } from '@mantine/core';

interface CompactDetailDrawerProps {
  opened: boolean;
  onClose: () => void;
  children: ReactNode;
}

export function CompactDetailDrawer({ opened, onClose, children }: CompactDetailDrawerProps) {
  const dialogRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!opened) return;

    const previousActiveElement = document.activeElement as HTMLElement | null;
    dialogRef.current?.focus();
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') onClose();
    };
    document.addEventListener('keydown', handleKeyDown);
    return () => {
      document.removeEventListener('keydown', handleKeyDown);
      previousActiveElement?.focus();
    };
  }, [onClose, opened]);

  if (!opened) return null;

  return (
    <Portal>
      <Box
        onMouseDown={(event) => {
          if (event.target === event.currentTarget) onClose();
        }}
        style={{
          position: 'fixed',
          inset: 0,
          zIndex: 400,
          display: 'flex',
          justifyContent: 'flex-end',
          background: 'rgba(0, 0, 0, 0.68)',
        }}
      >
        <Box
          ref={dialogRef}
          role="dialog"
          aria-modal="true"
          aria-label="Evidence details"
          tabIndex={-1}
          style={{
            width: 'min(620px, 94vw)',
            height: '100%',
            display: 'flex',
            flexDirection: 'column',
            overflow: 'hidden',
            background: 'var(--mantine-color-dark-7)',
            borderLeft: '1px solid var(--mantine-color-dark-5)',
            boxShadow: '-12px 0 36px rgba(0, 0, 0, 0.42)',
          }}
        >
          {children}
        </Box>
      </Box>
    </Portal>
  );
}
