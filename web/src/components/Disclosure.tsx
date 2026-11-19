import { Box, Button, Collapse, Group } from '@mantine/core';
import { IconChevronDown } from '@tabler/icons-react';
import { useId, useState } from 'react';

// A section that starts closed: what a page shows first is what its reader
// needs first, and the rest is one click away. `actions` share the row of
// the control that opens it.
export function Disclosure({
  label,
  children,
  actions,
  defaultOpen = false,
}: {
  label: string;
  children: React.ReactNode;
  actions?: React.ReactNode;
  defaultOpen?: boolean;
}) {
  const id = useId();
  const [open, setOpen] = useState(defaultOpen);
  return (
    <Box>
      <Group justify={actions ? 'space-between' : 'flex-start'} align="center" gap="sm" wrap="wrap">
        {actions}
        <Button
          type="button"
          variant="subtle"
          color="gray"
          size="compact-xs"
          rightSection={(
            <IconChevronDown size={14} style={{ transform: open ? 'rotate(180deg)' : undefined }} />
          )}
          onClick={() => setOpen((value) => !value)}
          aria-expanded={open}
          aria-controls={id}
        >
          {label}
        </Button>
      </Group>
      <Collapse in={open}>
        {/* Mantine closes a section by its height alone, which leaves the
            content to screen readers and the Tab key. */}
        <Box id={id} pt="sm" aria-hidden={open ? undefined : true} style={open ? undefined : { visibility: 'hidden' }}>
          {children}
        </Box>
      </Collapse>
    </Box>
  );
}
