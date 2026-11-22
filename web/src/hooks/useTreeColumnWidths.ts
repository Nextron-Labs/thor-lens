import { useLocalStorage } from '@mantine/hooks';
import { useCallback, useMemo, useState } from 'react';

// A column of a tree table that the analyst can widen or narrow by its right
// edge. The room the columns leave is to the right of the last one.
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
  total: number;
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

  // The handle is on a column's right edge, and moving it moves that edge:
  // the column grows or shrinks, and the columns after it move along.
  const startResize = useCallback((column: TreeColumn, press: React.MouseEvent) => {
    press.preventDefault();
    press.stopPropagation();
    const startX = press.clientX;
    const startWidth = widths[column.id];
    const move = (moved: MouseEvent) => setWidth(column, startWidth + (moved.clientX - startX));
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

  // The width of the table's columns together: a table narrower than that
  // scrolls sideways.
  const total = useMemo(() => columns.reduce((sum, column) => sum + widths[column.id], 0), [columns, widths]);

  return { widths, total, resizing, startResize, adjust, reset };
}
