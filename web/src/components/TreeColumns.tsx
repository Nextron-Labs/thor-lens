import { Box } from '@mantine/core';
import { minimumTreeColumnWidth, type TreeColumn, type TreeColumnWidths } from '../hooks/useTreeColumnWidths';

const KEY_STEP = 10;

// The heading of a column that can be widened: its right edge is a handle to
// drag, to move with the arrow keys, and to double-click for the default
// width.
export function ResizableTreeTh({
  column,
  columns,
  children,
}: {
  column: TreeColumn;
  columns: TreeColumnWidths;
  // What the heading shows instead of the column's label, such as a button
  // that sorts by it.
  children?: React.ReactNode;
}) {
  const width = columns.widths[column.id];
  return (
    <th
      scope="col"
      className={column.className}
      title={column.title}
      style={{ width, position: 'sticky', userSelect: columns.resizing ? 'none' : undefined }}
    >
      <Box
        role="separator"
        aria-label={`Resize ${column.label} column`}
        aria-orientation="vertical"
        aria-valuemin={minimumTreeColumnWidth(column)}
        aria-valuenow={width}
        tabIndex={0}
        className="tree-resize-handle"
        data-resizing={columns.resizing === column.id || undefined}
        title="Drag to resize, double-click for the default width"
        onMouseDown={(press) => columns.startResize(column, press)}
        onDoubleClick={() => columns.reset(column)}
        onKeyDown={(press) => {
          if (press.key === 'ArrowLeft') {
            press.preventDefault();
            columns.adjust(column, -KEY_STEP);
          }
          if (press.key === 'ArrowRight') {
            press.preventDefault();
            columns.adjust(column, KEY_STEP);
          }
        }}
      />
      {children ?? column.label}
    </th>
  );
}

// The last heading of a tree table: it takes the room the columns leave, so
// that their widths are the ones the analyst set.
export function TreeFillerTh() {
  return <th aria-hidden="true" className="tree-filler" />;
}
