import { useState, useEffect, useCallback, useRef } from 'react';
import { Box, Menu, Text } from '@mantine/core';
import { IconCopy, IconFilter, IconFolderOff, IconSearch } from '@tabler/icons-react';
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
  // The selection whose copy failed; a new selection object hides the message again.
  const [copyFailedFor, setCopyFailedFor] = useState<SelectionState | null>(null);
  const dropdownRef = useRef<HTMLDivElement>(null);

  const handleSelectionChange = useCallback((e?: MouseEvent) => {
    // Don't show menu if clicking on input/textarea elements
    if (e) {
      const target = e.target as HTMLElement;
      if (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.isContentEditable) {
        return;
      }
    }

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

    // Check if selection is within an input/textarea
    const range = sel.getRangeAt(0);
    const container = range.commonAncestorContainer;
    let node: Node | null = container.nodeType === Node.TEXT_NODE ? container.parentElement : container as Node;
    while (node && node !== document.body) {
      if (node.nodeType === Node.ELEMENT_NODE) {
        const element = node as HTMLElement;
        if (element.tagName === 'INPUT' || element.tagName === 'TEXTAREA' || element.isContentEditable) {
          return; // Don't show menu for selections in input fields
        }
      }
      node = node.parentNode;
    }

    const selectedText = sel.toString().trim();
    if (selectedText.length < 2 || selectedText.length > 500) {
      return; // Too short or too long
    }

    // Get selection position
    const rect = range.getBoundingClientRect();

    setSelection({
      text: selectedText,
      x: rect.left + rect.width / 2,
      y: rect.bottom + 8,
    });
  }, [menuOpened]);

  useEffect(() => {
    // Only listen to mouseup, not selectionchange, to avoid interfering with text selection
    // The selectionchange event fires continuously during drag selection, which can interrupt it
    const handleMouseUp = (e: MouseEvent) => {
      if (e.button !== 0) return; // Ignore right-click; let the native context menu handle it
      // A click on one of this menu's items is not a new selection.
      if (dropdownRef.current?.contains(e.target as Node)) return;
      // Small delay to ensure selection is complete
      setTimeout(() => handleSelectionChange(e), 10);
    };

    // On right-click: if text is selected show our menu (with Copy) instead of the native one;
    // if nothing is selected, close our menu and let the native context menu through.
    // A table row or the evidence details that opened its own menu has prevented the
    // default already: close ours as well, so only one menu is open.
    const handleContextMenu = (e: MouseEvent) => {
      const sel = window.getSelection();
      if (!e.defaultPrevented && sel && !sel.isCollapsed && sel.toString().trim()) {
        const selectedText = sel.toString().trim();
        if (selectedText.length >= 2 && selectedText.length <= 500) {
          e.preventDefault();
          setSelection({ text: selectedText, x: e.clientX, y: e.clientY + 8 });
          setMenuOpened(true);
          return;
        }
      }
      setSelection(null);
      setMenuOpened(false);
    };

    document.addEventListener('mouseup', handleMouseUp);
    document.addEventListener('contextmenu', handleContextMenu);

    return () => {
      document.removeEventListener('mouseup', handleMouseUp);
      document.removeEventListener('contextmenu', handleContextMenu);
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

  // The write can be rejected (no permission, document not focused), and navigator.clipboard is
  // undefined outside a secure context (plain HTTP on a non-loopback host). On failure the menu
  // stays open with a message and the text stays selected, so the keyboard shortcut still works.
  const handleCopy = useCallback(async () => {
    if (!selection) return;
    try {
      await navigator.clipboard.writeText(selection.text);
    } catch {
      setCopyFailedFor(selection);
      return;
    }
    window.getSelection()?.removeAllRanges();
    setSelection(null);
    setMenuOpened(false);
  }, [selection]);

  if (!selection) {
    return null;
  }

  // Check if the selected text looks like a path
  const isPath = selection.text.includes('/') || selection.text.includes('\\');
  const parentPath = isPath ? extractParentPath(selection.text) : null;
  const canExtractPath = parentPath && parentPath !== selection.text;
  const copyFailed = copyFailedFor === selection;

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
        <Menu.Dropdown ref={dropdownRef}>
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
          <Menu.Item
            leftSection={<IconCopy size={14} />}
            onClick={() => void handleCopy()}
            closeMenuOnClick={false}
          >
            Copy string
          </Menu.Item>
          {copyFailed && (
            <Text size="xs" c="red" role="alert" px="sm" py={4} maw={240}>
              Could not copy automatically. The text is still selected: press Ctrl+C (Cmd+C on macOS).
            </Text>
          )}
        </Menu.Dropdown>
      </Menu>
    </Box>
  );
}

