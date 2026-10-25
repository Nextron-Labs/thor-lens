import { useEffect, useRef, type ReactNode } from 'react';
import { Box, FocusTrap, Portal } from '@mantine/core';

interface CompactDetailDrawerProps {
  opened: boolean;
  onClose: () => void;
  children: ReactNode;
}

// These own Escape: in a text field it would close the drawer and discard an
// unsent comment or tag with the pane, and an open menu or list closes itself.
const ESCAPE_OWNER_SELECTOR =
  'input, textarea, select, [contenteditable="true"], [role="menu"], [role="listbox"]';

export function CompactDetailDrawer({ opened, onClose, children }: CompactDetailDrawerProps) {
  const dialogRef = useRef<HTMLDivElement>(null);

  // FocusTrap moves focus into the drawer once the portal has mounted it;
  // closing returns focus to where it was.
  useEffect(() => {
    if (!opened) return;
    const previousActiveElement = document.activeElement as HTMLElement | null;
    return () => previousActiveElement?.focus();
  }, [opened]);

  // The content changes under the focus: the loaded event replaces its
  // placeholder, a reference opens another event. Focus on a control that went
  // away falls back to the dialog, where Tab and Escape keep working.
  useEffect(() => {
    if (opened && (!document.activeElement || document.activeElement === document.body)) {
      dialogRef.current?.focus();
    }
  });

  useEffect(() => {
    if (!opened) return;

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented || event.isComposing) return;
      const target = event.target instanceof Element ? event.target : null;
      if (target?.closest(ESCAPE_OWNER_SELECTOR)) return;
      onClose();
    };
    document.addEventListener('keydown', handleKeyDown);
    return () => document.removeEventListener('keydown', handleKeyDown);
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
        <FocusTrap innerRef={dialogRef}>
          <Box
            role="dialog"
            aria-modal="true"
            aria-label="Evidence details"
            // While it is open, useKeyboard keeps only the timeline shortcuts
            // for the event shown here.
            data-evidence-dialog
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
        </FocusTrap>
      </Box>
    </Portal>
  );
}
