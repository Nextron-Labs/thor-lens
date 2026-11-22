import { useLocalStorage } from '@mantine/hooks';
import { useCallback, useMemo, useState } from 'react';

// A column of a tree table that the analyst can widen. The first column of
// such a table, the tree itself, takes the room the others leave.
export interface TreeColumn {
  id: string;
  label: string;
  // The default width in pixels, and the least it can be narrowed to.
  width: number;
  minWidth?: number;
  className?: string;
  title?: string;
}

const DEFAULT_MIN_WIDTH = 36;

export function minimumTreeColumnWidth(column: TreeColumn): number {
  return column.minWidth ?? DEFAULT_MIN_WIDTH;
}

export interface TreeColumnWidths {
  widths: Record<string, number>;
  resizing: string | null;
  startResize: (column: TreeColumn, press: React.MouseEvent) => void;
  adjust: (column: TreeColumn, delta: number) => void;
  reset: (column: TreeColumn) => void;
}

// The widths of a tree table's columns, kept by the browser under
// storageKey. A stored width that is no number, or below a column's
// minimum, gives way to the default.
export function useTreeColumnWidths(storageKey: string, columns: readonly TreeColumn[]): TreeColumnWidths {
  const [stored, setStored] = useLocalStorage<Record<string, number>>({
    key: `thor-lens:tree-columns:${storageKey}:v1`,
    defaultValue: {},
    getInitialValueInEffect: false,
  });
  const [resizing, setResizing] = useState<string | null>(null);

  const widths = useMemo(() => {
    const resolved: Record<string, number> = {};
    for (const column of columns) {
      const value = (stored as Record<string, unknown> | null)?.[column.id];
      resolved[column.id] = typeof value === 'number' && Number.isFinite(value) && value >= minimumTreeColumnWidth(column)
        ? value
        : column.width;
    }
    return resolved;
  }, [columns, stored]);

  const setWidth = useCallback((column: TreeColumn, width: number) => {
    setStored((previous) => ({ ...(previous ?? {}), [column.id]: Math.max(minimumTreeColumnWidth(column), Math.round(width)) }));
  }, [setStored]);

  // The handle is on a column's left edge: the tree to its left gives and
  // takes the room, so moving the edge to the left widens the column.
  const startResize = useCallback((column: TreeColumn, press: React.MouseEvent) => {
    press.preventDefault();
    press.stopPropagation();
    const startX = press.clientX;
    const startWidth = widths[column.id];
    const move = (moved: MouseEvent) => setWidth(column, startWidth - (moved.clientX - startX));
    const stop = () => {
      setResizing(null);
      document.removeEventListener('mousemove', move);
      document.removeEventListener('mouseup', stop);
    };
    setResizing(column.id);
    document.addEventListener('mousemove', move);
    document.addEventListener('mouseup', stop);
  }, [setWidth, widths]);

  const adjust = useCallback((column: TreeColumn, delta: number) => {
    setWidth(column, widths[column.id] + delta);
  }, [setWidth, widths]);

  const reset = useCallback((column: TreeColumn) => {
    setStored((previous) => {
      const next = { ...(previous ?? {}) };
      delete next[column.id];
      return next;
    });
  }, [setStored]);

  return { widths, resizing, startResize, adjust, reset };
}
