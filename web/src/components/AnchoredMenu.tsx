import type { KeyboardEventHandler, ReactNode, Ref } from 'react';
import { Box, Menu } from '@mantine/core';

interface AnchoredMenuProps {
  // The viewport point the menu opens at, such as the pointer of a right-click.
  x: number;
  y: number;
  // Centre the menu below the point instead of starting it there.
  centered?: boolean;
  // Called on Escape, on a click outside and after the onClick of an item
  // (unless the item sets closeMenuOnClick={false}).
  onClose: () => void;
  dropdownRef?: Ref<HTMLDivElement>;
  // Keys pressed in the open menu, before the timeline shortcuts see them.
  onKeyDown?: KeyboardEventHandler<HTMLDivElement>;
  children: ReactNode;
}

const MENU_STYLES = {
  dropdown: {
    background: 'var(--mantine-color-dark-6)',
    border: '1px solid var(--mantine-color-dark-4)',
  },
  item: {
    fontSize: 12,
  },
};

// The open menu of the event context menu and the text selection menu. An
// item runs its action first; the menu closes afterwards.
export function AnchoredMenu({ x, y, centered = false, onClose, dropdownRef, onKeyDown, children }: AnchoredMenuProps) {
  return (
    <Box
      style={{
        position: 'fixed',
        left: x,
        top: y,
        transform: centered ? 'translateX(-50%)' : undefined,
        zIndex: 1000,
      }}
    >
      <Menu
        opened={true}
        onClose={onClose}
        position={centered ? 'bottom' : 'bottom-start'}
        withArrow
        arrowPosition="center"
        shadow="md"
        styles={MENU_STYLES}
      >
        <Menu.Target>
          <Box />
        </Menu.Target>
        <Menu.Dropdown ref={dropdownRef} onKeyDown={onKeyDown}>
          {children}
        </Menu.Dropdown>
      </Menu>
    </Box>
  );
}
