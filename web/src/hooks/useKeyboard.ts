import { useEffect } from 'react';
import { entityPath } from '../utils/entityPath';
import { SHORTCUTS, shortcutKeyName, type KeyboardHandlers, type Shortcut } from './shortcuts';

// A parent that is only a URL scheme, a run of separators, a \\?\ or \\.\
// prefix or ./ names no directory: as an exclusion it would match every path
// of its kind.
const BARE_PATH_PREFIX = /^(?:[A-Za-z][A-Za-z0-9+.-]*:\/\/\/?|[\\/]+(?:[?.][\\/])?|\.{1,2}[\\/])$/;

// Extract parent path from a file path
// C:\Users\Admin\test.exe → C:\Users\Admin\
// /var/log/app.log → /var/log/
// \\server\share\a.docx → \\server\share\
// https://example.com/a/b.js → https://example.com/a/
// "C:\Windows\System32\Taskmgr.exe" /2 → C:\Windows\System32\
// Of a command line or a detection summary, it is the parent of the path it
// names (see entityPath). The parent is a part of the input, every separator
// kept, because the server matches a path exclusion as a substring. Without
// a parent the input comes back unchanged.
export function extractParentPath(entity: string): string {
  if (!entity) return '';
  const path = entityPath(entity);
  if (!path) return entity;

  // Determine separator
  const hasBackslash = path.includes('\\');
  const hasForwardSlash = path.includes('/');
  
  let separator = '/';
  if (hasBackslash && !hasForwardSlash) {
    separator = '\\';
  } else if (hasBackslash && hasForwardSlash) {
    // Mixed - use whichever comes last as the path separator
    const lastBack = path.lastIndexOf('\\');
    const lastForward = path.lastIndexOf('/');
    separator = lastBack > lastForward ? '\\' : '/';
  }
  
  // Count the elements
  const parts = path.split(separator).filter(p => p.length > 0);
  if (parts.length <= 1) {
    return entity; // Can't extract parent, return original
  }
  
  // Cut after the separator in front of the last element (filename);
  // trailing separators belong to that element.
  let end = path.length;
  while (path[end - 1] === separator) end -= 1;
  const result = path.slice(0, path.lastIndexOf(separator, end - 1) + 1);

  return BARE_PATH_PREFIX.test(result) ? entity : result;
}

// Text entry, modal content and an open menu keep every key: the event
// menu's b, t, Shift+F and Shift+P act on the event it opened on.
const TEXT_ENTRY_OR_MODAL_SELECTOR =
  'input, textarea, select, [contenteditable="true"], .mantine-Modal-root, [role="menu"]';

// A focused widget owns Enter, Escape and the arrow keys: they activate,
// dismiss, move within or resize it (a timeline bucket is a role=button),
// so the shortcuts below must not act on them.
const WIDGET_SELECTOR =
  'button, a[href], summary, [role="button"], [role="tab"], [role="menuitem"], [role="slider"], [role="separator"]';

// Narrow screens show the evidence details in a modal dialog over the
// timeline (CompactDetailDrawer) and the filters in a drawer (App). While one
// is open, only the shortcuts for what it shows act: the others would move
// the selection, search, range or exclusions behind it, or open the details
// over the drawer. Both close on Escape themselves.
const keysWhere = (shownIn: 'inEvidenceDialog' | 'inFiltersDrawer') => new Set(
  SHORTCUTS.filter((shortcut) => shortcut[shownIn]).flatMap((shortcut) => shortcut.keys),
);
const OVERLAYS = [
  { selector: '[data-evidence-dialog]', keys: keysWhere('inEvidenceDialog') },
  { selector: '[data-filters-drawer]', keys: keysWhere('inFiltersDrawer') },
];

const SHORTCUTS_BY_KEY = new Map<string, Shortcut>(
  SHORTCUTS.flatMap((shortcut) => shortcut.keys.map((key) => [key, shortcut] as const)),
);

// These run their shortcut and keep their default action (scrolling, closing).
const KEYS_KEEPING_DEFAULT = new Set(['ArrowRight', 'ArrowLeft', 'Escape']);

export function useKeyboard(
  handlers: KeyboardHandlers,
  enabled: boolean = true
) {
  useEffect(() => {
    if (!enabled) return;

    const handleKeyDown = (e: KeyboardEvent) => {
      // Leave browser and operating-system shortcuts such as Command/Ctrl+C
      // untouched. The shortcuts below are single keys, Shift+F and Shift+P
      // aside.
      if (e.metaKey || e.ctrlKey || e.altKey) {
        return;
      }

      // A widget (menu, tabs, resize separator) already handled this key, or
      // an input method is composing text.
      if (e.defaultPrevented || e.isComposing) {
        return;
      }

      const target = e.target instanceof Element ? e.target : null;
      if (target?.closest(TEXT_ENTRY_OR_MODAL_SELECTOR)) {
        return;
      }
      const widgetKey = e.key === 'Enter' || e.key === 'Escape' || e.key.startsWith('Arrow');
      if (widgetKey && target?.closest(WIDGET_SELECTOR)) {
        return;
      }
      const key = shortcutKeyName(e);
      if (OVERLAYS.some(({ selector, keys }) => !keys.has(key) && document.querySelector(selector))) {
        return;
      }

      const shortcut = SHORTCUTS_BY_KEY.get(key);
      if (!shortcut) return;
      if (!KEYS_KEEPING_DEFAULT.has(e.key)) e.preventDefault();
      handlers[shortcut.handler]();
    };

    document.addEventListener('keydown', handleKeyDown);
    return () => document.removeEventListener('keydown', handleKeyDown);
  }, [handlers, enabled]);
}
