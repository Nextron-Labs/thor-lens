import { useEffect } from 'react';

interface KeyboardHandlers {
  onNext: () => void;
  onPrev: () => void;
  onToggleBookmark: () => void;
  onFocusSearch: () => void;
  onFocusTag: () => void;
  onOpenDetail: () => void;
  onCloseDetail: () => void;
  onClearBrushSelection: () => void;
  onAddEntityToExclusion: () => void;
  onAddPathToExclusion: () => void;
  onClearSearch: () => void;
}

// Extract parent path from a file path
// C:\Users\Admin\test.exe → C:\Users\Admin\
// /var/log/app.log → /var/log/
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
  
  // Split and remove last element
  const parts = path.split(separator).filter(p => p.length > 0);
  if (parts.length <= 1) {
    return path; // Can't extract parent, return original
  }
  
  parts.pop(); // Remove last element (filename)
  
  // Rejoin
  let result = parts.join(separator);
  
  // Add trailing separator
  if (result && !result.endsWith(separator)) {
    result += separator;
  }
  
  // Handle Windows drive prefix
  if (separator === '\\' && path.match(/^[A-Za-z]:\\/)) {
    // Ensure drive letter prefix is preserved
    if (!result.match(/^[A-Za-z]:\\/)) {
      result = path.substring(0, 3) + result;
    }
  }
  
  // Handle Unix root
  if (separator === '/' && path.startsWith('/') && !result.startsWith('/')) {
    result = '/' + result;
  }
  
  return result;
}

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

      // Don't handle if we're in an input
      const target = e.target as HTMLElement;
      if (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA') {
        return;
      }

      switch (e.key) {
        case 'j':
        case 'ArrowDown':
          e.preventDefault();
          handlers.onNext();
          break;
        case 'k':
        case 'ArrowUp':
          e.preventDefault();
          handlers.onPrev();
          break;
        case 'b':
          e.preventDefault();
          handlers.onToggleBookmark();
          break;
        case '/':
          e.preventDefault();
          handlers.onFocusSearch();
          break;
        case 't':
          e.preventDefault();
          handlers.onFocusTag();
          break;
        case 'd':
          e.preventDefault();
          handlers.onClearBrushSelection();
          break;
        case 'f':
          e.preventDefault();
          handlers.onAddEntityToExclusion();
          break;
        case 'p':
          e.preventDefault();
          handlers.onAddPathToExclusion();
          break;
        case 'c':
          e.preventDefault();
          handlers.onClearSearch();
          break;
        case 'Enter':
          e.preventDefault();
          handlers.onOpenDetail();
          break;
        case 'ArrowRight':
          handlers.onOpenDetail();
          break;
        case 'ArrowLeft':
        case 'Escape':
          handlers.onCloseDetail();
          break;
      }
    };

    document.addEventListener('keydown', handleKeyDown);
    return () => document.removeEventListener('keydown', handleKeyDown);
  }, [handlers, enabled]);
}
