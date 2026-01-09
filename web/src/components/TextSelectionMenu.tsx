import { useState, useEffect, useCallback } from 'react';
import { Box, Menu, Text } from '@mantine/core';
import { IconFilter, IconFolderOff, IconSearch } from '@tabler/icons-react';
import { extractParentPath } from '../hooks/useKeyboard';

interface TextSelectionMenuProps {
  onAddToExclusion: (pattern: string, filterType: 'entity' | 'path') => void;
  onSearchFor: (text: string) => void;
}

interface SelectionState {
  text: string;
  x: number;
  y: number;
}

export function TextSelectionMenu({ onAddToExclusion, onSearchFor }: TextSelectionMenuProps) {
  const [selection, setSelection] = useState<SelectionState | null>(null);
  const [menuOpened, setMenuOpened] = useState(false);

  const handleSelectionChange = useCallback(() => {
    const sel = window.getSelection();
    if (!sel || sel.isCollapsed || !sel.toString().trim()) {
      // Small delay before hiding to allow clicking menu items
      setTimeout(() => {
        if (!menuOpened) {
          setSelection(null);
        }
      }, 200);
      return;
    }

    const selectedText = sel.toString().trim();
    if (selectedText.length < 2 || selectedText.length > 500) {
      return; // Too short or too long
    }

    // Get selection position
    const range = sel.getRangeAt(0);
    const rect = range.getBoundingClientRect();

    setSelection({
      text: selectedText,
      x: rect.left + rect.width / 2,
      y: rect.bottom + 8,
    });
  }, [menuOpened]);

  useEffect(() => {
    document.addEventListener('selectionchange', handleSelectionChange);
    document.addEventListener('mouseup', handleSelectionChange);

    return () => {
      document.removeEventListener('selectionchange', handleSelectionChange);
      document.removeEventListener('mouseup', handleSelectionChange);
    };
  }, [handleSelectionChange]);

  const handleAddToExclusion = useCallback(() => {
    if (selection) {
      onAddToExclusion(selection.text, 'entity');
      window.getSelection()?.removeAllRanges();
      setSelection(null);
      setMenuOpened(false);
    }
  }, [selection, onAddToExclusion]);

  const handleAddPathToExclusion = useCallback(() => {
    if (selection) {
      const parentPath = extractParentPath(selection.text);
      if (parentPath) {
        onAddToExclusion(parentPath, 'path');
      }
      window.getSelection()?.removeAllRanges();
      setSelection(null);
      setMenuOpened(false);
    }
  }, [selection, onAddToExclusion]);

  const handleSearchFor = useCallback(() => {
    if (selection) {
      onSearchFor(selection.text);
      window.getSelection()?.removeAllRanges();
      setSelection(null);
      setMenuOpened(false);
    }
  }, [selection, onSearchFor]);

  if (!selection) {
    return null;
  }

  // Check if the selected text looks like a path
  const isPath = selection.text.includes('/') || selection.text.includes('\\');
  const parentPath = isPath ? extractParentPath(selection.text) : null;
  const canExtractPath = parentPath && parentPath !== selection.text;

  return (
    <Box
      style={{
        position: 'fixed',
        left: selection.x,
        top: selection.y,
        transform: 'translateX(-50%)',
        zIndex: 1000,
      }}
    >
      <Menu
        opened={true}
        onClose={() => {
          setMenuOpened(false);
          setSelection(null);
        }}
        onOpen={() => setMenuOpened(true)}
        position="bottom"
        withArrow
        arrowPosition="center"
        shadow="md"
        styles={{
          dropdown: {
            background: 'var(--mantine-color-dark-6)',
            border: '1px solid var(--mantine-color-dark-4)',
          },
          item: {
            fontSize: 12,
          },
        }}
      >
        <Menu.Target>
          <Box />
        </Menu.Target>
        <Menu.Dropdown>
          <Menu.Label>
            <Text size="xs" lineClamp={1} maw={200} title={selection.text}>
              "{selection.text}"
            </Text>
          </Menu.Label>
          <Menu.Item
            leftSection={<IconFilter size={14} />}
            onClick={handleAddToExclusion}
          >
            Add to exclusion filters
          </Menu.Item>
          {canExtractPath && (
            <Menu.Item
              leftSection={<IconFolderOff size={14} />}
              onClick={handleAddPathToExclusion}
            >
              Add parent path to exclusions
            </Menu.Item>
          )}
          <Menu.Divider />
          <Menu.Item
            leftSection={<IconSearch size={14} />}
            onClick={handleSearchFor}
          >
            Search for this
          </Menu.Item>
        </Menu.Dropdown>
      </Menu>
    </Box>
  );
}

