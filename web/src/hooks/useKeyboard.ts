import { useEffect } from 'react';
import { SHORTCUTS, type KeyboardHandlers, type Shortcut } from './shortcuts';

// A parent that is only a URL scheme, a run of separators or a \\?\ or \\.\
// prefix names no directory: as an exclusion it would match every path of
// its kind.
const BARE_PATH_PREFIX = /^(?:[A-Za-z][A-Za-z0-9+.-]*:\/\/\/?|[\\/]+(?:[?.][\\/])?)$/;

// Extract parent path from a file path
// C:\Users\Admin\test.exe → C:\Users\Admin\
// /var/log/app.log → /var/log/
// \\server\share\a.docx → \\server\share\
// https://example.com/a/b.js → https://example.com/a/
// The parent is a prefix of the input, every separator kept, because the
// server matches a path exclusion as a substring.
export function extractParentPath(path: string): string {
  if (!path) return '';
  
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
    return path; // Can't extract parent, return original
  }
  
  // Cut after the separator in front of the last element (filename);
  // trailing separators belong to that element.
  let end = path.length;
  while (path[end - 1] === separator) end -= 1;
  const result = path.slice(0, path.lastIndexOf(separator, end - 1) + 1);

  return BARE_PATH_PREFIX.test(result) ? path : result;
}

// Text entry and modal content keep every key.
const TEXT_ENTRY_OR_MODAL_SELECTOR =
  'input, textarea, select, [contenteditable="true"], .mantine-Modal-root';

// A focused widget owns Enter, Escape and the arrow keys: they activate,
// dismiss, move within or resize it (a timeline bucket is a role=button),
// so the shortcuts below must not act on them.
const WIDGET_SELECTOR =
  'button, a[href], summary, [role="button"], [role="tab"], [role="menuitem"], [role="slider"], [role="separator"]';

// Narrow screens show the evidence details in a modal dialog over the
// timeline (CompactDetailDrawer). While it is open, only the shortcuts for
// the event it shows act: the others would move the selection, search,
// range or exclusions behind it, and the dialog closes on Escape itself.
const EVIDENCE_DIALOG_SELECTOR = '[data-evidence-dialog]';
const EVIDENCE_DIALOG_KEYS = new Set(
  SHORTCUTS.filter((shortcut) => shortcut.inEvidenceDialog).flatMap((shortcut) => shortcut.keys),
);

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
      // untouched. The shortcuts below are intentionally single-key actions.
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
      if (!EVIDENCE_DIALOG_KEYS.has(e.key) && document.querySelector(EVIDENCE_DIALOG_SELECTOR)) {
        return;
      }

      const shortcut = SHORTCUTS_BY_KEY.get(e.key);
      if (!shortcut) return;
      if (!KEYS_KEEPING_DEFAULT.has(e.key)) e.preventDefault();
      handlers[shortcut.handler]();
    };

    document.addEventListener('keydown', handleKeyDown);
    return () => document.removeEventListener('keydown', handleKeyDown);
  }, [handlers, enabled]);
}
